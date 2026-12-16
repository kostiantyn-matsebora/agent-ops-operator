package nats

import (
	"context"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
)

// TestAckWaitOverridesTheBusLease pins Policy.AckWait (design
// conversation-inputs-on-convoy-queues, D6) against a real broker: a
// declaration's own AckWait governs its queue's redelivery, not
// WithLeaseDuration — shorter here, so a real-time wait proves it without
// waiting out the bus-wide default this file's other tests all share.
func TestAckWaitOverridesTheBusLease(t *testing.T) {
	const short = 100 * time.Millisecond // well under openBus's own testLease (600ms)
	inv := []commandbus.Declaration{
		{Queue: "ackwait-queue", Kind: commandbus.KindDefault, Policy: commandbus.Policy{Attempts: 5, AckWait: short}},
	}
	b := openBus(t, newScope(t), WithInventory(inv))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	task, err := b.Submit(ctx, commandbus.SubmitRequest{
		Queue: "ackwait-queue", Kind: commandbus.KindDefault, CommandID: "cmd-ackwait", Key: "key-ackwait",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	claimed, err := b.Claim(ctx, "ackwait-queue", "c1")
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if claimed.UID != task.UID {
		t.Fatalf("claimed %s, want %s", claimed.UID, task.UID)
	}

	// Past the declaration's own short AckWait, well under testLease: a
	// lapse honoring only the bus default would not have redelivered yet.
	time.Sleep(short + 200*time.Millisecond)

	redelivered, err := b.Claim(ctx, "ackwait-queue", "c2")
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
