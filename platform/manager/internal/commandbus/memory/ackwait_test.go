package memory_test

import (
	"context"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
)

// TestAckWaitOverridesTheBusLease pins Policy.AckWait (design
// conversation-inputs-on-convoy-queues, D6): a declaration's own AckWait
// governs its queue's redelivery, not the bus-wide WithLeaseDuration, in
// either direction — shorter here, so the virtual clock proves it without
// waiting out the long bus default.
func TestAckWaitOverridesTheBusLease(t *testing.T) {
	const (
		busDefault = time.Hour
		short      = 10 * time.Millisecond
	)
	inv := []commandbus.Declaration{
		{Queue: "ackwait-queue", Kind: commandbus.KindDefault, Policy: commandbus.Policy{Attempts: 5, AckWait: short}},
	}
	backing := memory.New(memory.WithInventory(inv), memory.WithLeaseDuration(busDefault))
	bus := backing.Bus()
	ctx := context.Background()

	task, err := bus.Submit(ctx, commandbus.SubmitRequest{
		Queue: "ackwait-queue", Kind: commandbus.KindDefault, CommandID: "cmd-ackwait", Key: "key-ackwait",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	claimed, err := bus.Claim(ctx, "ackwait-queue", "c1")
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if claimed.UID != task.UID {
		t.Fatalf("claimed %s, want %s", claimed.UID, task.UID)
	}

	// Past the declaration's own short AckWait, well under the bus-wide
	// default: a lapse that honored only the bus default would not have
	// happened yet, and this Claim would find nothing.
	backing.Advance(short + time.Second)

	claimCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	redelivered, err := bus.Claim(claimCtx, "ackwait-queue", "c2")
	if err != nil {
		t.Fatalf("Claim after the declaration's own AckWait lapsed: %v", err)
	}
	if redelivered.UID != task.UID {
		t.Fatalf("claimed %s, want the lapsed task %s redelivered", redelivered.UID, task.UID)
	}
	if redelivered.Attempt != 2 {
		t.Fatalf("Attempt = %d, want 2 (the lapse counted as a failed attempt)", redelivered.Attempt)
	}
}
