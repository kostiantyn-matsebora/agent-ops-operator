//go:build conformance

package conformance

import (
	"strings"
	"testing"
	"time"
)

// The input-consumer checklist (openspec specs/input-consumer, docs/contracts/
// runtime.md), driven against the REAL input-consumer binary and the test stub
// harness (test/stubruntime, a harness on the runtime-host library) over
// FakeManager's work endpoints. The stub's directives script what an agent
// cannot be asked to do on cue: hold a run open, stall, fail the harness.
//
//	IC-1  the pod claims as a named consumer, starts the run on the harness,
//	      and reports its report once, with the convo and run id added
//	IC-2  a run longer than the lease is renewed, at least three times a lease
//	IC-3  a run past RUN_TIMEOUT_MS is cancelled, seen to stop, then failed
//	      with the reason timeout, and never reported as done
//	IC-4  a renewal refused as lost cancels the run and reports nothing; the
//	      input is claimed again
//	IC-5  a harness failure is reported with the harness's own reason
//	IC-6  a restarted consumer gets its held unit back and reattaches: the run
//	      is not started a second time
//
// The idle exit (LC-2) is pinned on the real runtimes by TestRuntimeOllamaIdleExit
// and TestRuntimePiIdleExit, a whole minute each, so it is not repeated here.

// stubPod starts the stub harness and the input-consumer for one conversation.
func stubPod(t *testing.T, mgr *FakeManager, convo string, extra ...string) *Pod {
	t.Helper()
	env := append([]string{
		"CONTROL_URL=" + mgr.URL(),
		"CONVO_ID=" + convo,
		"POD_NAME=stub-pod",
		"WORKSPACE=" + t.TempDir(),
		"HOME=" + t.TempDir(),
		"RUNTIME_IDLE_TTL_M=10",
	}, extra...)
	return startBinaryPod(t, "stub-harness", "test/stubruntime", env)
}

func stubUnit(runID, convo, task string) map[string]any {
	return map[string]any{"runId": runID, "convo": convo, "promptVars": map[string]string{"USER_TASK": task}}
}

func completionOf(mgr *FakeManager, runID string) (WorkCompletion, bool) {
	for _, c := range mgr.WorkCompletions() {
		if c.RunID == runID {
			return c, true
		}
	}
	return WorkCompletion{}, false
}

func TestInputConsumerClaimsRunsAndReportsOnce(t *testing.T) { // IC-1
	mgr := NewFakeManager(t, "unused")
	pod := stubPod(t, mgr, "ic-1")
	mgr.QueueWork(stubUnit("ic1-run", "ic-1", "echo hello"))
	waitFor(t, "the report", 20*time.Second, func() bool { _, ok := completionOf(mgr, "ic1-run"); return ok })

	c, _ := completionOf(mgr, "ic1-run")
	if c.Raw["status"] != "succeeded" || c.Raw["result"] != "[stub] hello" || c.Raw["convo"] != "ic-1" || c.Raw["runId"] != "ic1-run" {
		t.Fatalf("the report must be the harness's with convo and runId added: %+v", c.Raw)
	}
	time.Sleep(time.Second)
	if n := len(mgr.WorkCompletions()); n != 1 {
		t.Fatalf("a run is reported once, got %d reports", n)
	}
	if got := strings.Count(pod.Harness.Output(), "run ic1-run directive=echo"); got != 1 {
		t.Fatalf("the run must be started on the harness once, got %d:\n%s", got, pod.Output())
	}
	assertConsumerLongPolled(t, mgr, "stub-pod")
}

func TestInputConsumerRenewsALongRunAtLeastThreeTimesALease(t *testing.T) { // IC-2
	mgr := NewFakeManager(t, "unused")
	mgr.SetWorkLeaseMs(900) // a third is 300ms, below the harness's own 2s Retry-After
	stubPod(t, mgr, "ic-2")
	mgr.QueueWork(stubUnit("ic2-run", "ic-2", "hold 3"))
	waitFor(t, "the held run to report", 30*time.Second, func() bool { _, ok := completionOf(mgr, "ic2-run"); return ok })

	renewals := mgr.WorkRenewals()
	if len(renewals) < 6 {
		t.Fatalf("a 3s run under a 900ms lease needs a renewal every 300ms or so, got %d", len(renewals))
	}
	for i := 1; i < len(renewals); i++ {
		if gap := renewals[i].At.Sub(renewals[i-1].At); gap > 900*time.Millisecond {
			t.Fatalf("renewals %d and %d are %s apart, over the lease", i-1, i, gap)
		}
	}
	if n := len(mgr.WorkCompletions()); n != 1 {
		t.Fatalf("a renewed run is delivered and reported once, got %d reports", n)
	}
}

func TestInputConsumerCancelsAPastLimitRunBeforeFailingIt(t *testing.T) { // IC-3
	mgr := NewFakeManager(t, "unused")
	pod := stubPod(t, mgr, "ic-3", "RUN_TIMEOUT_MS=700")
	mgr.QueueWork(stubUnit("ic3-run", "ic-3", "hold 30"))
	waitFor(t, "the timeout failure", 20*time.Second, func() bool { return len(mgr.WorkFailures()) > 0 })
	mgr.ClearWork()

	f := mgr.WorkFailures()[0]
	if f.Reason != "timeout" || f.RunID != "ic3-run" || f.Consumer != "stub-pod" {
		t.Fatalf("the failure must name the reason timeout, the run and the consumer: %+v", f)
	}
	if _, reported := completionOf(mgr, "ic3-run"); reported {
		t.Fatal("a cancelled run is never reported as done")
	}
	if pod.Harness.Exited() {
		t.Fatalf("the harness must survive a cancel it honours:\n%s", pod.Output())
	}
}

func TestInputConsumerAbandonsARunWhoseClaimWasLost(t *testing.T) { // IC-4
	mgr := NewFakeManager(t, "unused")
	mgr.SetWorkLeaseMs(900)
	pod := stubPod(t, mgr, "ic-4")
	mgr.QueueWork(stubUnit("ic4-run", "ic-4", "hold 30"))
	waitFor(t, "the first renewal", 20*time.Second, func() bool { return len(mgr.WorkRenewals()) > 0 })
	mgr.LoseClaim("ic-4")

	waitFor(t, "the input to be claimed again under its new run id", 20*time.Second, func() bool {
		return strings.Contains(pod.Harness.Output(), "run ic4-run-again directive=hold")
	})
	mgr.ClearWork()
	if fs := mgr.WorkFailures(); len(fs) != 0 {
		t.Fatalf("a lost claim reports nothing for the abandoned run, got %+v", fs)
	}
	if _, reported := completionOf(mgr, "ic4-run"); reported {
		t.Fatal("a lost claim reports nothing for the abandoned run")
	}
}

func TestInputConsumerReportsAHarnessFailureWithItsReason(t *testing.T) { // IC-5
	mgr := NewFakeManager(t, "unused")
	stubPod(t, mgr, "ic-5")
	mgr.QueueWork(stubUnit("ic5-run", "ic-5", "harness-error"))
	waitFor(t, "the failure", 20*time.Second, func() bool { return len(mgr.WorkFailures()) > 0 })
	mgr.ClearWork()

	if f := mgr.WorkFailures()[0]; f.Reason != "harness-error" || f.RunID != "ic5-run" {
		t.Fatalf("a failed run reports the harness's own reason: %+v", f)
	}
	if _, reported := completionOf(mgr, "ic5-run"); reported {
		t.Fatal("a run with no report is failed, never completed")
	}
}

func TestARestartedInputConsumerReattachesAndDoesNotStartTheRunTwice(t *testing.T) { // IC-6
	mgr := NewFakeManager(t, "unused")
	pod := stubPod(t, mgr, "ic-6")
	mgr.QueueWork(stubUnit("ic6-run", "ic-6", "hold 3"))
	waitFor(t, "the run to start", 20*time.Second, func() bool {
		return strings.Contains(pod.Harness.Output(), "run ic6-run directive=hold")
	})
	pod.Consumer.Stop() // the consumer container restarts; the harness keeps the run

	env := []string{
		"CONTROL_URL=" + mgr.URL(), "CONVO_ID=ic-6", "POD_NAME=stub-pod", "RUNTIME_IDLE_TTL_M=10",
		"RUN_API_ADDR=" + runAPIAddrOf(t, pod),
	}
	start(t, "input-consumer-restarted", build(t, "platform/input-consumer"), env)
	waitFor(t, "the reattached run to report", 30*time.Second, func() bool { _, ok := completionOf(mgr, "ic6-run"); return ok })

	if got := strings.Count(pod.Harness.Output(), "run ic6-run directive=hold"); got != 1 {
		t.Fatalf("the run must start once and be reattached, started %d times:\n%s", got, pod.Harness.Output())
	}
	if n := len(mgr.WorkCompletions()); n != 1 {
		t.Fatalf("one report for one run, got %d", n)
	}
	if fs := mgr.WorkFailures(); len(fs) != 0 {
		t.Fatalf("a restart is not a failure: %+v", fs)
	}
}

// runAPIAddrOf is the loopback address the pod's harness serves the run API on.
func runAPIAddrOf(t *testing.T, pod *Pod) string {
	t.Helper()
	for _, kv := range pod.Consumer.cmd.Env {
		if v, ok := strings.CutPrefix(kv, "RUN_API_ADDR="); ok {
			return v
		}
	}
	t.Fatal("the pod's consumer carries no RUN_API_ADDR")
	return ""
}
