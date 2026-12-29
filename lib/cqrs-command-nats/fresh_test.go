package nats

import (
	"context"
	"testing"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

// TestRunningWaitsOutALaggingMirror pins #619: Running through a handle that
// did not write must still list every held lease even when that handle's own
// watch is lagging behind the stream, not only when it happens to have
// already caught up. The lag is injected deterministically (setDelay)
// instead of relied on from CI load, so a regression of fresh()'s wait
// budget, or of the fence between markApplied and absorb in feed, fails this
// test on every run instead of occasionally in CI.
func TestRunningWaitsOutALaggingMirror(t *testing.T) {
	scope := newScope(t)
	// first's own lease outlives the delay below, several times over: the
	// claim this test reads back must still be live when second's lagging
	// mirror finally absorbs it, or the assertion would be testing a genuine
	// lapse instead of the staleness #619 is about.
	first := openBus(t, scope, WithLeaseDuration(10*time.Second))
	second := openBus(t, scope)
	// Four record writes land on the shared bucket before Running is read below:
	// two submits, two claims. At 600ms each, in feed's own serial order, the
	// fourth lands at 2.4s — past the 2s budget #619 flaked against, and well
	// inside freshWaitBudget.
	second.mirror.setDelay(600 * time.Millisecond)

	const queue = command.QueueConversation
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	a := sub(t, first, "cmd-lag-a", "key-lag-a")
	sub(t, first, "cmd-lag-b", "key-lag-b")
	if _, err := first.Claim(ctx, queue, "c1"); err != nil {
		t.Fatalf("Claim a: %v", err)
	}
	claimedB, err := first.Claim(ctx, queue, "c1")
	if err != nil {
		t.Fatalf("Claim b: %v", err)
	}

	got, err := second.Running(ctx, []command.Queue{queue}, "")
	if err != nil {
		t.Fatalf("Running: %v", err)
	}
	if len(got) != 2 || got[0].UID != a.UID || got[1].UID != claimedB.UID {
		t.Fatalf("Running under a lagging mirror = %+v, want both claimed tasks in log order", got)
	}
}
