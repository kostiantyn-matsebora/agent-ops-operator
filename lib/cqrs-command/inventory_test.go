package command

import (
	"testing"
	"time"
)

// The input family is declared so that no limit another queue lives with can
// drop a person's message (design D1, D2 and D6 of
// conversation-inputs-on-convoy-queues).
func TestInputFamilyDeclaresNoTTLUnboundedRetryAndALongAckWait(t *testing.T) {
	d, ok := Resolve(DefaultInventory(), QueueConversationInput, KindDefault)
	if !ok {
		t.Fatalf("%s is not declared", QueueConversationInput)
	}
	p := d.Policy
	if p.TTL != 0 {
		t.Errorf("TTL = %v, want none: an input never expires", p.TTL)
	}
	if !p.NeverDrop {
		t.Errorf("NeverDrop = false, want an unbounded retry that never dead-letters")
	}
	if p.ParkCoolOff != 0 {
		t.Errorf("ParkCoolOff = %v, want none: nothing is ever parked", p.ParkCoolOff)
	}
	if p.AckWait <= InputRunLimit {
		t.Errorf("AckWait = %v, want it past the runtime's run limit %v", p.AckWait, InputRunLimit)
	}
	if p.AckWait != InputRunLimit+InputAckMargin {
		t.Errorf("AckWait = %v, want the run limit plus the %v margin", p.AckWait, InputAckMargin)
	}
	if p.DedupWindow < 24*time.Hour {
		t.Errorf("DedupWindow = %v, want it past the longest retry of a submit", p.DedupWindow)
	}
	if p.DeliveryTTL != 0 {
		t.Errorf("DeliveryTTL = %v, want a convoy queue, not a hand-over queue", p.DeliveryTTL)
	}
}

// Only the input family is NeverDrop: every other queue keeps the bounds it
// had, so the family is not a way around a limit by accident.
func TestOnlyTheInputFamilyIsNeverDropAndOnlyItDeclaresAnAckWait(t *testing.T) {
	for _, d := range DefaultInventory() {
		isInput := d.Queue == QueueConversationInput
		if d.Policy.NeverDrop != isInput {
			t.Errorf("%s/%s NeverDrop = %v, want %v", d.Queue, d.Kind, d.Policy.NeverDrop, isInput)
		}
		if (d.Policy.AckWait > 0) != isInput {
			t.Errorf("%s/%s AckWait = %v, want one only for the input family", d.Queue, d.Kind, d.Policy.AckWait)
		}
		if !isInput && d.Policy.Attempts < 1 {
			t.Errorf("%s/%s declares no attempts and is not NeverDrop", d.Queue, d.Kind)
		}
	}
}

// The family needs no kind of its own: any kind a producer names resolves to
// the family's one declaration.
func TestInputFamilyResolvesEveryKind(t *testing.T) {
	d, ok := Resolve(DefaultInventory(), QueueConversationInput, "Input")
	if !ok || !d.Policy.NeverDrop {
		t.Fatalf("a typed kind on the input queue resolved to %+v, %v, want the family's declaration", d, ok)
	}
}
