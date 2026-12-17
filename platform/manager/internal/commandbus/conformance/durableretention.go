package conformance

import (
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
)

// Scenario for the durable family's own promise (design
// conversation-inputs-on-convoy-queues, D1, task 2.2, and the change's own
// command-bus spec scenario "A waiting input does not expire"): a queue
// whose Declaration never ends a task in the dead-letter drop (Policy.Attempts
// <= 0) must not have that promise undone by a bucket-wide retention TTL a
// backend applies to everything else.

// shortRetentionBacking is implemented by a backend whose record retention
// is a BUS-WIDE knob it can open deliberately short (nats' own
// WithDeadLetterRetention) — lowering that knob on the shared Backing every
// other scenario in a Run/RunInventory call shares would let a real bucket
// TTL delete ANY key still mid-scenario, dead or not, so this scenario needs
// its own, independently-opened Bus to drive the knob down. A backend with
// no such bucket-wide concept at all (memory's entrylog) need not implement
// it — Advance's own wait is this scenario's whole proof there instead,
// already true by construction (viewOf's own "unbounded means never
// expires" convention, entrylog's lapse() mirror of it).
type shortRetentionBacking interface {
	// OpenShortRetention returns an independent Bus whose dead-letter/bucket
	// retention is maxAge, short enough to wait past within a test.
	OpenShortRetention(maxAge time.Duration) commandbus.Bus
}

// durableQueueOf names the Queue inv declares with unbounded attempts today
// ("in.conversation", design D1) — found by the Policy this scenario is
// actually about, rather than the literal name, so a future queue declared
// the same way is covered with no change here. inv is RunInventory's own
// (DefaultInventory, or a real broker's scaled copy of it), never
// DefaultInventory() fetched fresh, so this stays in step with whichever
// durations the rest of the suite is actually driving.
func durableQueueOf(t *testing.T, inv []commandbus.Declaration) (commandbus.Queue, commandbus.Kind) {
	t.Helper()
	for _, d := range inv {
		if d.Policy.Attempts <= 0 && d.Policy.DeliveryTTL <= 0 {
			return d.Queue, d.Kind
		}
	}
	t.Fatal("conformance: no queue in the inventory declares unbounded attempts (Policy.Attempts <= 0) — durable-retention scenario has nothing to drive")
	return "", ""
}

// shortRetentionMaxAge is short enough to wait past within scenarioTimeout,
// doubled by nats' own bus.go (a bucket's own TTL is deadLetterMaxAge*2) —
// see testConversationInputOutlivesDeadLetterRetention's own wait below.
const shortRetentionMaxAge = 150 * time.Millisecond

// testConversationInputOutlivesDeadLetterRetention submits one task of the
// durable family, waits past a deliberately short bucket-wide retention
// window, and finds it still waiting and still claimable — proving the
// window never reached it, not merely that nothing got around to expiring
// it yet. On a backend with no bucket-wide retention concept (memory) this
// is true by construction and the scenario confirms it with the same
// wait, over the shared Backing, rather than skipping.
func testConversationInputOutlivesDeadLetterRetention(t *testing.T, open func() Backing, inv []commandbus.Declaration) {
	t.Helper()
	queue, kind := durableQueueOf(t, inv)
	ctx, cancel := withTimeout()
	defer cancel()

	backing := open()
	bus := backing.Bus()
	if srb, ok := backing.(shortRetentionBacking); ok {
		bus = srb.OpenShortRetention(shortRetentionMaxAge)
	}

	task, err := bus.Submit(ctx, req(queue, kind, "cmd-durable-retention", "key-durable-retention"))
	mustNoErr(t, err, "Submit")

	// Past the short bucket-wide retention window (nats' own TTL is
	// maxAge*2) with margin; harmless on a backend with no such mechanism.
	backing.Advance(2*shortRetentionMaxAge + time.Second)

	got, err := bus.GetTask(ctx, task.UID)
	mustNoErr(t, err, "GetTask past the dead-letter/bucket retention window")
	if got.State != commandbus.StateQueued {
		t.Fatalf("state past the retention window = %v, want Queued — a waiting input must not expire", got.State)
	}

	claimed, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim past the retention window")
	if claimed.UID != task.UID {
		t.Fatalf("claimed %s past the retention window, want %s still claimable", claimed.UID, task.UID)
	}
}
