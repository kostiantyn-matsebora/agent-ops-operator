package controller

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// lapseEveryAttempt lets the held claim's lease lapse unreported, then claims
// and lets it lapse again, up to the queue's last attempt: a holder whose
// connection dropped and that nobody reports.
func lapseEveryAttempt(t *testing.T, backing interface{ Advance(time.Duration) }, bus commandbus.Bus, lease time.Duration, held commandbus.Task) commandbus.Task {
	t.Helper()
	task := held
	for n := task.Attempt; n < task.MaxAttempts; n++ {
		backing.Advance(lease + time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		next, err := bus.(commandbus.KeyClaimer).ClaimKey(ctx, convinput.Queue, "conv-1", "pod-a")
		cancel()
		if err != nil {
			t.Fatalf("claim attempt %d: %v", n+1, err)
		}
		task = next
	}
	backing.Advance(lease + time.Second)
	return task
}

func TestADeadLetteredInputIsRecordedOnceAndFreesTheConversation(t *testing.T) {
	r, backing, held := heldRunFixture(t, corev1.PodRunning)
	withRouter(r)
	task := lapseEveryAttempt(t, backing, r.Bus, backing.LeaseDuration(), held)
	if got, err := r.Bus.GetTask(context.Background(), task.UID); err != nil || got.State != commandbus.StateDead {
		t.Fatalf("task = %+v err=%v, want Dead after the last lapsed lease", got, err)
	}
	// Nothing updated the record: it still names the run whose claim is gone.
	if rec, _, err := r.Conversations.Get(context.Background(), "conv-1"); err != nil || rec.Inflight == nil {
		t.Fatalf("record = %+v err=%v, want the run still inflight", rec, err)
	}

	for pass := 1; pass <= 3; pass++ {
		reconcileConv1(t, r)
	}

	runs, err := r.Runs.List(context.Background(), "conv-1")
	if err != nil || len(runs) != 1 || runs[0].Status != "failed" ||
		runs[0].Result != "not run: run lost on every one of 5 attempts" {
		t.Fatalf("runs = %+v err=%v, want ONE final failed run across three passes", runs, err)
	}
	got, _, err := r.Conversations.Get(context.Background(), "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Inflight != nil {
		t.Fatalf("inflight = %+v, want the dead input's run cleared", got.Inflight)
	}
	if got.Phase == state.PhaseClosed {
		t.Fatal("the conversation was closed, want it left open for a reply")
	}
}

func TestAnInputStillBeingRetriedIsNotNoticed(t *testing.T) {
	r, backing, _ := heldRunFixture(t, corev1.PodRunning)
	withRouter(r)
	backing.Advance(backing.LeaseDuration() + time.Second) // one lapse, four attempts left
	rec, _, err := r.Conversations.Get(context.Background(), "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.noticeDeadInputs(context.Background(), &rec); err != nil {
		t.Fatal(err)
	}
	if runs, _ := r.Runs.List(context.Background(), "conv-1"); len(runs) != 0 {
		t.Fatalf("runs = %+v, want none for an input that will be delivered again", runs)
	}
	if rec.Inflight == nil {
		t.Fatal("inflight cleared for an input that is not dead")
	}
}

func TestNoticeDeadInputsWithNoRouterDoesNothing(t *testing.T) {
	r, _, _ := heldRunFixture(t, corev1.PodRunning)
	rec, _, err := r.Conversations.Get(context.Background(), "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.noticeDeadInputs(context.Background(), &rec); err != nil {
		t.Fatalf("a reconciler with no Router has nothing to say and must not fail: %v", err)
	}
}
