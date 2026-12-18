package nats

import (
	"context"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
)

// A pod's input-consumer is already inside a long poll when a Coordinator
// member's result lands. The input must reach it within seconds, not at the end
// of the poll, and not only after the pod has gone.
func TestAnInputSubmittedDuringALongPollReachesIt(t *testing.T) {
	scope := newScope(t)
	pod := openShipped(t, scope, time.Minute)
	other := openShipped(t, scope, time.Minute) // another manager replica submits

	first := submitInput(t, pod, "in-1", "conv-a")
	got := claimWithin(t, pod, "conv-a", "pod-a", 5*time.Second)
	if err := pod.Settle(context.Background(), got.UID, got.Lease.Token); err != nil {
		t.Fatalf("settle: %v", err)
	}
	_ = first

	type res struct {
		task commandbus.Task
		err  error
		at   time.Time
	}
	done := make(chan res, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		task, err := pod.ClaimKey(ctx, inQueue, "conv-a", "pod-a")
		done <- res{task, err, time.Now()}
	}()
	time.Sleep(2 * time.Second)
	submitted := time.Now()
	submitInput(t, other, "in-2", "conv-a")

	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("the poll returned %v instead of the input submitted %s earlier", r.err, time.Since(submitted))
		}
		if d := r.at.Sub(submitted); d > 8*time.Second {
			t.Fatalf("the input took %s to reach a poll that was already open", d)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("an open poll never saw the input submitted during it")
	}
}
