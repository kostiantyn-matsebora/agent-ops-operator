package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// leaseDivisor makes a poll, and so a renewal, come at least three times per
// lease: one may be lost to a slow call and the claim still holds.
const leaseDivisor = 3

type outcomeKind int

const (
	outcomeDone    outcomeKind = iota // the run completed: deliver its report
	outcomeFail                       // the run is over without a report: fail the claim
	outcomeAbandon                    // the claim is lost: report nothing, claim again
)

// outcome is what supervising one run decided to tell the manager.
type outcome struct {
	kind   outcomeKind
	report json.RawMessage
	reason FailReason
	detail string
}

// ErrHarnessExited ends the process after the claim has been failed: the
// harness container is gone, and only a restart of this one (the kubelet's
// restartPolicy) lets the harness container's own restart be waited for again.
var ErrHarnessExited = errors.New("harness exited")

// activeRun is the claim being supervised and the pacing it implies.
type activeRun struct {
	unit       Unit
	started    time.Time
	leaseMs    int
	retryAfter time.Duration
	// renewedAt is the last moment the manager is known to have extended the
	// claim (or handed it over). The manager's own deadline is no earlier.
	renewedAt time.Time
}

// handle runs one claimed input to its report. Only an error that needs a
// restart escapes; a report the manager never takes is logged and the loop
// goes on.
func (c *Consumer) handle(ctx context.Context, u Unit) error {
	out, err := c.supervise(ctx, u)
	if errors.Is(err, ErrHarnessGone) {
		// The run died with its process. Fail the claim so the input comes
		// back after the bus's delay, then leave: a consumer that stays would
		// claim the input again against a harness that is not there.
		c.log.Printf("run %s: %v", u.RunID, err)
		if reportErr := c.report(ctx, u, failed(ReasonHarnessExited, "the harness process is not running")); reportErr != nil {
			return reportErr
		}
		return fmt.Errorf("%w: %w", ErrHarnessExited, err)
	}
	if err != nil {
		return err
	}
	return c.report(ctx, u, out)
}

// supervise starts the run, or reattaches to it, and holds it until it ends.
func (c *Consumer) supervise(ctx context.Context, u Unit) (outcome, error) {
	r := &activeRun{unit: u, leaseMs: u.LeaseMs}
	retry, err := c.start(ctx, r)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, ErrCancelIgnored) || errors.Is(err, ErrHarnessGone) {
			return outcome{}, err
		}
		c.log.Printf("run %s did not start: %v", u.RunID, err)
		return failed(ReasonStartFailed, sanitize(err.Error())), nil
	}
	r.started = c.clk.Now()
	r.renewedAt = r.started
	r.retryAfter = retry
	return c.poll(ctx, r)
}

// start posts the run. A harness still busy with another run id is holding a
// run whose claim this pod lost earlier, so that run is cancelled first.
func (c *Consumer) start(ctx context.Context, r *activeRun) (time.Duration, error) {
	retry, err := c.hx.Start(ctx, r.unit)
	var busy *BusyError
	if !errors.As(err, &busy) {
		return retry, err
	}
	c.log.Printf("harness is still running %s: cancelling it before %s", busy.RunID, r.unit.RunID)
	if _, err := c.cancelAndWait(ctx, r, busy.RunID); err != nil {
		return 0, err
	}
	return c.hx.Start(ctx, r.unit)
}

// poll is the supervision loop: wait, read the run, renew the claim.
func (c *Consumer) poll(ctx context.Context, r *activeRun) (outcome, error) {
	for {
		if err := c.clk.Sleep(ctx, c.pollInterval(r)); err != nil {
			return outcome{}, fmt.Errorf("stopping: %w", err)
		}
		st, err := c.readRun(ctx, r)
		switch {
		case ctx.Err() != nil:
			return outcome{}, fmt.Errorf("stopping: %w", ctx.Err())
		case errors.Is(err, ErrRunUnknown):
			return failed(ReasonHarnessExited, "the harness lost the run"), nil
		case err != nil:
			return outcome{}, err
		}
		out, finished, err := c.judge(ctx, r, st)
		if finished || err != nil {
			return out, err
		}
	}
}

// readRun reads the run's status. An unknown run and a harness that is gone
// are returned as they are; any other failure to read (a timeout, a 5xx) may be
// a harness busy with the work, so the run is assumed to go on. The assumption
// is bounded by the run's own limit: past RUN_TIMEOUT_MS the run is cancelled,
// and a harness that still cannot answer ends the process (ErrCancelIgnored).
func (c *Consumer) readRun(ctx context.Context, r *activeRun) (RunStatus, error) {
	st, err := c.hx.Status(ctx, r.unit.RunID)
	switch {
	case err == nil:
		return st, nil
	case ctx.Err() != nil, errors.Is(err, ErrRunUnknown), errors.Is(err, ErrHarnessGone):
		return RunStatus{}, err
	}
	c.log.Printf("run %s status unreadable, assuming it still runs: %v", r.unit.RunID, err)
	return RunStatus{State: StateRunning, RetryAfter: r.retryAfter}, nil
}

// pollInterval is the smaller of the harness's Retry-After and a third of the
// lease, and never past the run's limit, so a long hint cannot starve a
// renewal or push the timeout late.
func (c *Consumer) pollInterval(r *activeRun) time.Duration {
	d := time.Duration(r.leaseMs) * time.Millisecond / leaseDivisor
	if r.retryAfter > 0 && r.retryAfter < d {
		d = r.retryAfter
	}
	if left := c.set.RunTimeout - c.clk.Now().Sub(r.started); left < d {
		d = left
	}
	return max(d, 0)
}

// judge acts on one reading of a run. finished is true once the outcome is
// decided.
func (c *Consumer) judge(ctx context.Context, r *activeRun, st RunStatus) (out outcome, finished bool, err error) {
	switch st.State {
	case StateCompleted:
		return outcome{kind: outcomeDone, report: st.Report}, true, nil
	case StateFailed:
		out, err = c.stop(ctx, r, reasonOf(st))
		return out, true, err
	case StateRunning:
		return c.renewOrStop(ctx, r, st)
	}
	return outcome{}, true, fmt.Errorf("unhandled run state %q", st.State)
}

// renewOrStop applies the run limit to a run that is still running, then holds
// the claim for another interval.
func (c *Consumer) renewOrStop(ctx context.Context, r *activeRun, st RunStatus) (out outcome, finished bool, err error) {
	if c.clk.Now().Sub(r.started) >= c.set.RunTimeout {
		out, err = c.stop(ctx, r, ReasonTimeout)
		return out, true, err
	}
	leaseMs, err := c.mgr.Renew(ctx, r.unit)
	switch {
	case errors.Is(err, ErrClaimLost):
		c.log.Printf("claim on %s lost, cancelling the run: %v", r.unit.RunID, err)
		out, err = c.abandon(ctx, r)
		return out, true, err
	case err != nil && c.lapsed(r):
		// The manager could not be reached for a whole lease, so it has given
		// the input to another claim by now. Whatever this run reports will be
		// refused, and finishing it would run the input twice.
		c.log.Printf("renewing %s failed for a full lease (%s), treating the claim as lost: %v",
			r.unit.RunID, c.clk.Now().Sub(r.renewedAt), err)
		out, err = c.abandon(ctx, r)
		return out, true, err
	case err != nil:
		c.log.Printf("renewing %s failed, the next poll retries: %v", r.unit.RunID, err)
	default:
		r.leaseMs = leaseMs
		r.renewedAt = c.clk.Now()
	}
	r.retryAfter = st.RetryAfter
	return outcome{}, false, nil
}

// lapsed is true once a full lease has passed since the manager last extended
// the claim.
func (c *Consumer) lapsed(r *activeRun) bool {
	return r.leaseMs > 0 && c.clk.Now().Sub(r.renewedAt) >= time.Duration(r.leaseMs)*time.Millisecond
}

// stop cancels the run and, once it has stopped, tells the manager why. A run
// that completed in the instant before the cancel took effect did execute, so
// its report is delivered: failing it would run completed work again.
func (c *Consumer) stop(ctx context.Context, r *activeRun, reason FailReason) (outcome, error) {
	final, err := c.cancelAndWait(ctx, r, r.unit.RunID)
	if err != nil {
		return outcome{}, err
	}
	if final.State == StateCompleted {
		return outcome{kind: outcomeDone, report: final.Report}, nil
	}
	return failed(reason, ""), nil
}

// abandon cancels a run whose claim is gone. Nothing is reported for it.
func (c *Consumer) abandon(ctx context.Context, r *activeRun) (outcome, error) {
	if _, err := c.cancelAndWait(ctx, r, r.unit.RunID); err != nil {
		return outcome{}, err
	}
	return outcome{kind: outcomeAbandon}, nil
}

func failed(reason FailReason, detail string) outcome {
	return outcome{kind: outcomeFail, reason: reason, detail: detail}
}

// reasonOf is the reason a failed run gives, or a generic one when it gave none.
func reasonOf(st RunStatus) FailReason {
	if st.Reason == "" {
		return reasonUnspecified
	}
	return FailReason(sanitize(st.Reason))
}

// cancelAndWait cancels `target` and waits until it is no longer running,
// holding the claim with renewals meanwhile. A run still running when the wait
// ends is a harness that ignores cancel: ErrCancelIgnored, and the caller
// reports nothing. A refused connection is not waited out: the process is
// gone, so the run is over, and ErrHarnessGone comes back at once.
func (c *Consumer) cancelAndWait(ctx context.Context, r *activeRun, target string) (RunStatus, error) {
	if err := c.requestCancel(ctx, target); err != nil {
		return RunStatus{}, err
	}
	deadline := c.clk.Now().Add(c.set.CancelWait)
	for {
		st, err := c.hx.Status(ctx, target)
		switch {
		case ctx.Err() != nil:
			return RunStatus{}, fmt.Errorf("stopping: %w", ctx.Err())
		case errors.Is(err, ErrHarnessGone):
			return RunStatus{}, err
		case errors.Is(err, ErrRunUnknown):
			return RunStatus{State: StateFailed}, nil
		case err == nil && st.State != StateRunning:
			return st, nil
		}
		left := deadline.Sub(c.clk.Now())
		if left <= 0 {
			return RunStatus{}, fmt.Errorf("%w: run %s still running after %s", ErrCancelIgnored, target, c.set.CancelWait)
		}
		c.renewQuietly(ctx, r)
		if err := c.clk.Sleep(ctx, min(c.set.CancelPoll, left)); err != nil {
			return RunStatus{}, fmt.Errorf("stopping: %w", err)
		}
	}
}

// requestCancel asks the harness to stop the run. A cancel that does not go
// through is only logged (the wait that follows finds out whether the run
// stopped); a harness that is gone is the one answer that ends the wait.
func (c *Consumer) requestCancel(ctx context.Context, target string) error {
	err := c.hx.Cancel(ctx, target)
	if errors.Is(err, ErrHarnessGone) {
		return err
	}
	if err != nil {
		c.log.Printf("cancel of %s did not go through: %v", target, err)
	}
	return nil
}

// renewQuietly keeps a claim alive during a cancel wait. A refusal changes
// nothing: the run is being stopped either way.
func (c *Consumer) renewQuietly(ctx context.Context, r *activeRun) {
	_, err := c.mgr.Renew(ctx, r.unit)
	if err != nil {
		c.log.Printf("renewing %s during cancel: %v", r.unit.RunID, err)
		return
	}
	r.renewedAt = c.clk.Now()
}
