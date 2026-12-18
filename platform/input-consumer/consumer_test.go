package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestCompletedRunIsReportedThenThePodIdlesOut(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	r.hx.startRetry = time.Second
	r.hx.before = []RunStatus{running(time.Second), completedWith(`{"status":"succeeded"}`)}
	r.start()

	if err := r.idle(2); err != nil {
		t.Fatalf("Run = %v, want nil after an idle exit", err)
	}
	assertOrder(t, r.rec.all(),
		"ready", "claim", "start:run-1", "status:running", "renew", "status:completed", "done",
		"claim", "claim-abandoned", "shutdown")
	if got := string(r.mgr.done[0]); got != `{"status":"succeeded"}` {
		t.Fatalf("done carried %s", got)
	}
	assertAbsent(t, r.rec.all(), "failed")
}

func TestReadinessIsAwaitedBeforeTheFirstClaim(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.hx.readyErrs = 2
	r.start()

	if err := r.idle(1); err != nil {
		t.Fatal(err)
	}
	assertOrder(t, r.rec.all(), "ready", "ready", "ready", "claim")
	if got := r.rec.count("ready"); got != 3 {
		t.Fatalf("ready polled %d times, want 3", got)
	}
}

func TestALongRunIsHeldByRenewalsPastTheLease(t *testing.T) {
	t.Parallel()
	const polls = 40
	r := newRig(t)
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	r.hx.startRetry = time.Second
	script := make([]RunStatus, 0, polls+1)
	for i := 0; i < polls; i++ {
		script = append(script, running(time.Second))
	}
	script = append(script, completedWith(`{"status":"succeeded"}`))
	r.hx.before = script
	began := r.clk.Now()
	r.start()

	if err := r.idle(2); err != nil {
		t.Fatal(err)
	}
	if got := r.rec.count("renew"); got != polls {
		t.Fatalf("renewals = %d, want one per running poll (%d)", got, polls)
	}
	if lasted := polls * time.Second; lasted <= 9*time.Second {
		t.Fatalf("test run %s does not outlast the lease", lasted)
	}
	if r.clk.Now().Sub(began) < polls*time.Second {
		t.Fatalf("virtual time did not pass the whole run")
	}
	assertOrder(t, r.rec.all(), "done")
	assertAbsent(t, r.rec.all(), "failed")
}

func TestThePollIntervalIsTheSmallerOfRetryAfterAndAThirdOfTheLease(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		retryAfter time.Duration
		leaseMs    int
		want       time.Duration
	}{
		{"a Retry-After longer than a third of the lease is clamped", 60 * time.Second, 9000, 3 * time.Second},
		{"a Retry-After shorter than a third of the lease is kept", time.Second, 9000, time.Second},
		{"no Retry-After falls back to a third of the lease", 0, 9000, 3 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.mgr.claims = []claimStep{give(unit("run-1", tc.leaseMs))}
			r.hx.startRetry = tc.retryAfter
			r.hx.before = []RunStatus{running(tc.retryAfter), running(tc.retryAfter), completedWith(`{}`)}
			r.start()
			if err := r.idle(2); err != nil {
				t.Fatal(err)
			}
			for i, got := range r.clk.slept()[:3] {
				if got != tc.want {
					t.Fatalf("sleep %d = %s, want %s (sleeps %v)", i, got, tc.want, r.clk.slept())
				}
			}
		})
	}
}

func TestARenewedLeaseReplacesTheOneTheClaimStartedWith(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	r.mgr.renew = func(Unit) (int, error) { return 3000, nil }
	r.hx.before = []RunStatus{running(0), running(0), completedWith(`{}`)}
	r.start()
	if err := r.idle(2); err != nil {
		t.Fatal(err)
	}
	if got := r.clk.slept()[:2]; got[0] != 3*time.Second || got[1] != time.Second {
		t.Fatalf("sleeps %v, want 3s then a third of the renewed 3s lease", got)
	}
}

func TestALostClaimCancelsTheRunReportsNothingAndClaimsAgain(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.claims = []claimStep{give(unit("run-1", 9000)), give(unit("run-2", 9000))}
	renews := 0
	r.mgr.renew = func(Unit) (int, error) {
		renews++
		if renews == 1 {
			return 0, ErrClaimLost
		}
		return 9000, nil
	}
	r.hx.before = []RunStatus{running(0), running(0), running(0), completedWith(`{}`)}
	r.hx.after = []RunStatus{running(0), failedRun("cancelled")}
	r.start()

	if err := r.idle(3); err != nil {
		t.Fatal(err)
	}
	ev := r.rec.all()
	assertOrder(t, ev, "start:run-1", "renew", "cancel:run-1", "status:failed", "claim", "start:run-2")
	if len(r.mgr.failed) != 0 {
		t.Fatalf("the lost run was failed: %v", r.mgr.failed)
	}
	// run-1 reported nothing: the only done is run-2's.
	if got := r.rec.count("done"); got != 1 {
		t.Fatalf("done reported %d times, want 1 (run-2 only): %v", got, ev)
	}
}

func TestATimedOutRunIsCancelledAndSeenToStopBeforeItIsFailed(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.c.set.RunTimeout = 10 * time.Second
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	r.hx.before = []RunStatus{running(0)}
	r.hx.after = []RunStatus{running(0), running(0), failedRun("cancelled")}
	r.start()

	if err := r.idle(2); err != nil {
		t.Fatal(err)
	}
	ev := r.rec.all()
	assertOrder(t, ev, "cancel:run-1", "status:running", "status:running", "status:failed", "failed:timeout")
	if r.mgr.failed[0].Reason != ReasonTimeout {
		t.Fatalf("reason %q", r.mgr.failed[0].Reason)
	}
	// Nothing says "failed" while the run still reads running.
	cancelAt := slices.Index(ev, "cancel:run-1")
	failedAt := slices.Index(ev, "failed:timeout")
	if stopped := slices.Index(ev[cancelAt:], "status:failed"); stopped < 0 || cancelAt+stopped > failedAt {
		t.Fatalf("failed reported before the run stopped: %v", ev)
	}
	// The run is given exactly its limit: the poll is cut to the time left.
	if elapsed := r.clk.slept(); sumTo(elapsed, 10*time.Second) != 10*time.Second {
		t.Fatalf("polls %v do not land on the 10s limit", elapsed)
	}
}

// sumTo adds sleeps until the total reaches limit and returns the total.
func sumTo(sleeps []time.Duration, limit time.Duration) time.Duration {
	var total time.Duration
	for _, s := range sleeps {
		total += s
		if total >= limit {
			break
		}
	}
	return total
}

func TestAFailedRunIsCancelledThenFailedWithItsReason(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, reason string
		want         FailReason
	}{
		{"the harness's own reason is passed on", "harness-exited", ReasonHarnessExited},
		{"a reason the harness gave is kept verbatim", "out-of-memory", "out-of-memory"},
		{"a failed run with no reason still reports one", "", reasonUnspecified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
			r.hx.before = []RunStatus{running(0), failedRun(tc.reason)}
			r.hx.after = []RunStatus{failedRun(tc.reason)}
			r.start()
			if err := r.idle(2); err != nil {
				t.Fatal(err)
			}
			assertOrder(t, r.rec.all(), "status:failed", "cancel:run-1", "status:failed", "failed:"+string(tc.want))
			assertAbsent(t, r.rec.all(), "done")
		})
	}
}

func TestARunThatTimesOutOnEveryAttemptIsFailedOnEveryAttempt(t *testing.T) {
	t.Parallel()
	const attempts = 3
	r := newRig(t)
	r.c.set.RunTimeout = 5 * time.Second
	for i := 0; i < attempts; i++ {
		r.mgr.claims = append(r.mgr.claims, give(unit("run-1", 9000)))
	}
	r.hx.before = []RunStatus{running(0)}
	r.hx.after = []RunStatus{failedRun("cancelled")}
	r.start()
	r.rec.waitCount(t, "failed:timeout", attempts)

	if got := r.rec.count("claim"); got < attempts {
		t.Fatalf("claimed %d times, want %d", got, attempts)
	}
	if err := r.idle(attempts + 1); err != nil {
		t.Fatal(err)
	}
}

func TestACompletedRunIsNotFailedByTheCancelThatRaceditToStopIt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.c.set.RunTimeout = 5 * time.Second
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	r.hx.before = []RunStatus{running(0)}
	r.hx.after = []RunStatus{completedWith(`{"status":"succeeded"}`)}
	r.start()
	if err := r.idle(2); err != nil {
		t.Fatal(err)
	}
	assertOrder(t, r.rec.all(), "cancel:run-1", "status:completed", "done")
	assertAbsent(t, r.rec.all(), "failed")
}

func TestACancelThatIsNotHonouredExitsWithoutReporting(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.c.set.RunTimeout = 5 * time.Second
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	r.hx.before = []RunStatus{running(0)}
	r.hx.after = []RunStatus{running(0)}
	r.start()

	err := r.result()
	if !errors.Is(err, ErrCancelIgnored) {
		t.Fatalf("Run = %v, want ErrCancelIgnored", err)
	}
	ev := r.rec.all()
	assertAbsent(t, ev, "done")
	assertAbsent(t, ev, "failed")
	assertAbsent(t, ev, "shutdown")
	if r.rec.count("renew") == 0 {
		t.Fatalf("the claim was not held while the cancel was awaited: %v", ev)
	}
}

func TestAHarnessThatVanishesDuringACancelIsNotReportedOn(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.c.set.RunTimeout = 5 * time.Second
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	r.hx.before = []RunStatus{running(0)}
	r.hx.after = []RunStatus{unreachable()}
	r.start()
	if err := r.result(); !errors.Is(err, ErrCancelIgnored) {
		t.Fatalf("Run = %v, want ErrCancelIgnored", err)
	}
	assertAbsent(t, r.rec.all(), "failed")
}

func TestARestartedConsumerReattachesToTheRunItHolds(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	// The manager hands the held unit back with the same run id, as it does
	// for a repeat ask by the same consumer.
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	r.hx.before = []RunStatus{running(0), completedWith(`{}`)}
	r.start()
	if err := r.idle(2); err != nil {
		t.Fatal(err)
	}
	assertOrder(t, r.rec.all(), "start:run-1", "renew", "done")
	if !slices.Equal(r.hx.started, []string{"run-1"}) {
		t.Fatalf("started %v", r.hx.started)
	}
}

func TestStartingTheRunAgainWhileAStaleRunHoldsTheHarnessCancelsTheStaleOne(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.claims = []claimStep{give(unit("run-2", 9000))}
	r.hx.startErr = []error{&BusyError{RunID: "run-1"}}
	r.hx.before = []RunStatus{completedWith(`{}`)}
	r.hx.after = []RunStatus{failedRun("cancelled")}
	r.start()
	r.rec.waitCount(t, "done", 1)
	assertOrder(t, r.rec.all(), "start:run-2", "cancel:run-1", "status:failed", "start:run-2")
}

func TestAStartThatFailsFailsTheClaim(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	r.hx.startErr = []error{errors.New("connection refused")}
	r.start()
	if err := r.idle(2); err != nil {
		t.Fatal(err)
	}
	if got := r.mgr.failed; len(got) != 1 || got[0].Reason != ReasonStartFailed || got[0].Detail == "" {
		t.Fatalf("failed = %+v", got)
	}
}

func TestARunTheHarnessLostIsFailedAsHarnessExited(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	r.hx.before = nil // GET /run answers 404: the harness restarted
	r.start()
	if err := r.idle(2); err != nil {
		t.Fatal(err)
	}
	assertOrder(t, r.rec.all(), "status:unknown", "failed:harness-exited")
	assertAbsent(t, r.rec.all(), "cancel")
}

func TestAStatusThatCannotBeReadIsPolledAgainAndTheClaimStaysRenewed(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	r.hx.before = []RunStatus{unreachable(), unreachable(), completedWith(`{}`)}
	r.start()
	if err := r.idle(2); err != nil {
		t.Fatal(err)
	}
	if got := r.rec.count("renew"); got != 2 {
		t.Fatalf("renewals = %d, want 2", got)
	}
	assertOrder(t, r.rec.all(), "status:unreachable", "status:unreachable", "status:completed", "done")
}

func TestARenewalThatFailsWithoutALostClaimDoesNotEndTheRun(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	n := 0
	r.mgr.renew = func(Unit) (int, error) {
		n++
		if n == 1 {
			return 0, &StatusError{Path: pathWorkRenew, Status: 503}
		}
		return 9000, nil
	}
	r.hx.before = []RunStatus{running(0), running(0), completedWith(`{}`)}
	r.start()
	if err := r.idle(2); err != nil {
		t.Fatal(err)
	}
	assertAbsent(t, r.rec.all(), "cancel")
	assertOrder(t, r.rec.all(), "done")
}

func TestAnIdlePodAbandonsItsPullBeforeItShutsTheHarnessDown(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.start()
	if err := r.idle(1); err != nil {
		t.Fatalf("Run = %v, want nil: an idle exit is a success", err)
	}
	assertOrder(t, r.rec.all(), "ready", "claim", "claim-abandoned", "shutdown")
	assertAbsent(t, r.rec.all(), "start")
}

func TestAnInputClaimedAsThePodGoesIdleIsRunNotDropped(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.claims = []claimStep{lateUnit(r.rec, unit("run-1", 9000))}
	r.hx.before = []RunStatus{completedWith(`{}`)}
	r.start()
	r.rec.waitCount(t, "claim", 1)
	r.clk.advance(r.c.set.IdleTTL)

	r.rec.waitCount(t, "done", 1)
	// The pod only idles out once the run it was handed is reported.
	if err := r.idle(2); err != nil {
		t.Fatal(err)
	}
	assertOrder(t, r.rec.all(), "claim-abandoned", "start:run-1", "done", "claim", "claim-abandoned", "shutdown")
	if got := r.rec.count("shutdown"); got != 1 {
		t.Fatalf("shutdown %d times", got)
	}
}

func TestTheIdleLimitCountsFromTheEndOfTheLastRun(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	r.hx.before = []RunStatus{running(0), running(0), completedWith(`{}`)}
	r.start()
	r.rec.waitCount(t, "done", 1)
	r.rec.waitCount(t, "claim", 2)
	// Advancing less than the idle limit from the run's end does not idle out.
	r.clk.advance(r.c.set.IdleTTL - time.Second)
	if got := r.rec.count("shutdown"); got != 0 {
		t.Fatalf("the pod idled out early")
	}
	if err := r.idle(2); err != nil {
		t.Fatal(err)
	}
}

func TestAClaimTheManagerFailsIsRetriedAfterABackoff(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.claims = []claimStep{claimFails(errors.New("502")), give(unit("run-1", 9000))}
	r.hx.before = []RunStatus{completedWith(`{}`)}
	r.start()
	if err := r.idle(3); err != nil {
		t.Fatal(err)
	}
	if got := r.clk.slept()[0]; got != 5*time.Second {
		t.Fatalf("backoff %s, want 5s", got)
	}
	assertOrder(t, r.rec.all(), "claim", "claim", "start:run-1", "done")
}

func TestAManagerThatRefusesTheConsumerEndsTheProcess(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.claims = []claimStep{claimFails(ErrRefused)}
	r.start()
	if err := r.result(); !errors.Is(err, ErrRefused) {
		t.Fatalf("Run = %v, want ErrRefused", err)
	}
	assertAbsent(t, r.rec.all(), "shutdown")
}

func TestATerminationSignalEndsTheLoopWithoutShuttingTheHarnessDown(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.start()
	r.rec.waitCount(t, "claim", 1)
	err := r.stop()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	assertAbsent(t, r.rec.all(), "shutdown")
}

func TestAShutdownTheHarnessRefusesIsAnError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		err     error
		wantErr bool
	}{
		{"a refusal is an error", &StatusError{Path: pathShutdown, Status: 500}, true},
		{"a dropped connection is the harness exiting", errors.New("EOF"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.hx.shutdownErr = tc.err
			r.start()
			if err := r.idle(1); (err != nil) != tc.wantErr {
				t.Fatalf("Run = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

// The harness container died: nothing listens on loopback. The claim is failed
// at once with harness-exited, the process exits non-zero so the kubelet
// restarts it, and the run is never polled for as if it were still going.
func TestARefusedConnectionFailsTheClaimAsHarnessExitedAndEndsTheProcess(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	r.hx.before = []RunStatus{running(0), gone()}
	r.start()

	err := r.result()
	if !errors.Is(err, ErrHarnessExited) || !errors.Is(err, ErrHarnessGone) {
		t.Fatalf("Run = %v, want ErrHarnessExited", err)
	}
	ev := r.rec.all()
	assertOrder(t, ev, "start:run-1", "status:running", "renew", "status:gone", "failed:harness-exited")
	assertAbsent(t, ev, "cancel")
	assertAbsent(t, ev, "done")
	assertAbsent(t, ev, "shutdown")
	if got := r.rec.count("status:gone"); got != 1 {
		t.Fatalf("a refused connection was read %d times, want it believed at once", got)
	}
}

func TestARefusedConnectionAtStartFailsTheClaimAsHarnessExited(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	r.hx.startErr = []error{ErrHarnessGone}
	r.start()
	if err := r.result(); !errors.Is(err, ErrHarnessExited) {
		t.Fatalf("Run = %v, want ErrHarnessExited", err)
	}
	assertOrder(t, r.rec.all(), "start:run-1", "failed:harness-exited")
}

// cancelAndWait must not wait out its whole window on a process that is gone.
func TestACancelAgainstAGoneHarnessReturnsAtOnceWithoutWaiting(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.c.set.RunTimeout = 5 * time.Second
	r.c.set.CancelWait = time.Hour // a wait that would show in the virtual clock
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	r.hx.before = []RunStatus{running(0)}
	r.hx.after = []RunStatus{gone()}
	r.start()

	if err := r.result(); !errors.Is(err, ErrHarnessExited) {
		t.Fatalf("Run = %v, want ErrHarnessExited", err)
	}
	if got := r.rec.count("status:gone"); got != 1 {
		t.Fatalf("the cancel wait read the gone harness %d times, want once", got)
	}
	if after := r.clk.Now().Sub(time.Unix(1_700_000_000, 0)); after > time.Minute {
		t.Fatalf("virtual time advanced %s: the cancel wait was not cut short", after)
	}
	assertOrder(t, r.rec.all(), "cancel:run-1", "status:gone", "failed:harness-exited")
}

// A status that merely times out stays "assume running", and its bound is the
// run limit: the run is cancelled at RUN_TIMEOUT_MS and a harness that cannot
// answer even then ends the process.
func TestAStatusThatKeepsTimingOutIsBoundedByTheRunLimit(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.c.set.RunTimeout = 20 * time.Second
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	r.hx.before = []RunStatus{unreachable()}
	r.hx.after = []RunStatus{unreachable()}
	r.start()

	if err := r.result(); !errors.Is(err, ErrCancelIgnored) {
		t.Fatalf("Run = %v, want ErrCancelIgnored", err)
	}
	assertAbsent(t, r.rec.all(), "failed")
	if r.rec.count("status:unreachable") < 3 {
		t.Fatalf("a timed-out read must be polled again: %v", r.rec.all())
	}
}

// The scenario: the manager is unreachable for longer than a lease, every
// renewal fails, and the run finishes meanwhile. The consumer does not hold a
// claim any more, so it cancels the run, reports nothing, and claims again.
func TestRenewalsFailingForAFullLeaseLoseTheClaimAndTheRunReportsNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.claims = []claimStep{give(unit("run-1", 9000)), give(unit("run-2", 9000))}
	var down bool
	r.mgr.renew = func(u Unit) (int, error) {
		if u.RunID == "run-1" {
			down = true
		}
		if down && u.RunID == "run-1" {
			return 0, errors.New("manager unreachable")
		}
		return 9000, nil
	}
	r.hx.before = []RunStatus{running(0), running(0), running(0), running(0), completedWith(`{}`)}
	r.hx.after = []RunStatus{failedRun("cancelled")}
	r.start()

	if err := r.idle(3); err != nil {
		t.Fatal(err)
	}
	ev := r.rec.all()
	assertOrder(t, ev, "start:run-1", "renew", "renew", "renew", "cancel:run-1", "claim", "start:run-2")
	if i := slices.Index(ev, "done"); i < slices.Index(ev, "start:run-2") {
		t.Fatalf("the abandoned run reported before the next one started: %v", ev)
	}
	if len(r.mgr.failed) != 0 {
		t.Fatalf("a lost claim is not failed: %v", r.mgr.failed)
	}
}

// Short of a full lease a failing renewal is still retried at the next poll.
func TestRenewalsFailingForLessThanALeaseKeepTheRun(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.claims = []claimStep{give(unit("run-1", 9000))}
	n := 0
	r.mgr.renew = func(Unit) (int, error) {
		n++
		if n <= 2 { // two failures: 6s of the 9s lease
			return 0, errors.New("manager unreachable")
		}
		return 9000, nil
	}
	r.hx.before = []RunStatus{running(0), running(0), running(0), completedWith(`{}`)}
	r.start()
	if err := r.idle(2); err != nil {
		t.Fatal(err)
	}
	assertAbsent(t, r.rec.all(), "cancel")
	assertOrder(t, r.rec.all(), "done")
}
