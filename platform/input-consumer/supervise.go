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

// activeRun is the claim being supervised and the pacing it implies.
type activeRun struct {
	unit       Unit
	started    time.Time
	leaseMs    int
	retryAfter time.Duration
}

// handle runs one claimed input to its report. Only an error that needs a
// restart escapes; a report the manager never takes is logged and the loop
// goes on.
func (c *Consumer) handle(ctx context.Context, u Unit) error {
	out, err := c.supervise(ctx, u)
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
		if ctx.Err() != nil || errors.Is(err, ErrCancelIgnored) {
			return outcome{}, err
		}
		c.log.Printf("run %s did not start: %v", u.RunID, err)
		return failed(ReasonStartFailed, sanitize(err.Error())), nil
	}
	r.started = c.clk.Now()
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
		st, err := c.hx.Status(ctx, r.unit.RunID)
		if ctx.Err() != nil {
			return outcome{}, fmt.Errorf("stopping: %w", ctx.Err())
		}
		if errors.Is(err, ErrRunUnknown) {
			return failed(ReasonHarnessExited, "the harness lost the run"), nil
		}
		if err != nil {
			c.log.Printf("run %s status unreadable, assuming it still runs: %v", r.unit.RunID, err)
			st = RunStatus{State: StateRunning, RetryAfter: r.retryAfter}
		}
		out, finished, err := c.judge(ctx, r, st)
		if finished || err != nil {
			return out, err
		}
	}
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
	case err != nil:
		c.log.Printf("renewing %s failed, the next poll retries: %v", r.unit.RunID, err)
	default:
		r.leaseMs = leaseMs
	}
	r.retryAfter = st.RetryAfter
	return outcome{}, false, nil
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
// reports nothing.
func (c *Consumer) cancelAndWait(ctx context.Context, r *activeRun, target string) (RunStatus, error) {
	if err := c.hx.Cancel(ctx, target); err != nil {
		c.log.Printf("cancel of %s did not go through: %v", target, err)
	}
	deadline := c.clk.Now().Add(c.set.CancelWait)
	for {
		st, err := c.hx.Status(ctx, target)
		switch {
		case ctx.Err() != nil:
			return RunStatus{}, fmt.Errorf("stopping: %w", ctx.Err())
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

// renewQuietly keeps a claim alive during a cancel wait. A refusal changes
// nothing: the run is being stopped either way.
func (c *Consumer) renewQuietly(ctx context.Context, r *activeRun) {
	if _, err := c.mgr.Renew(ctx, r.unit); err != nil {
		c.log.Printf("renewing %s during cancel: %v", r.unit.RunID, err)
	}
}
