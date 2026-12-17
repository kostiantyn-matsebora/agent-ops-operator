package conformance

import (
	"context"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
)

// This file is the tester's own coverage of durableretention.go's defensive
// branches: durableQueueOf's own "nothing to drive" Fatal, and
// testConversationInputOutlivesDeadLetterRetention's two Fatalf checks,
// which only fire on an inventory with nothing durable, or a backend that
// actually lets a waiting input expire.

// TestDurableQueueOfFailsOnAnInventoryWithNoDurableQueue covers
// durableQueueOf's own Fatal: an inventory with no queue declaring
// unbounded attempts leaves this helper nothing to drive.
func TestDurableQueueOfFailsOnAnInventoryWithNoDurableQueue(t *testing.T) {
	inv := []commandbus.Declaration{
		{Queue: "bounded", Kind: commandbus.KindDefault, Policy: commandbus.Policy{Attempts: 3}},
	}
	bare := isolatedRun(func(t *testing.T) { t.Helper(); durableQueueOf(t, inv) })
	if !bare.Failed() {
		t.Fatal("want durableQueueOf to fail when no declaration is durable")
	}
}

// wrongRetentionStateBus forwards GetTask to the real bus but reports Dead
// regardless of the task's real state — the "a waiting input does not
// expire" check's own corruption.
type wrongRetentionStateBus struct{ commandbus.Bus }

func (b wrongRetentionStateBus) GetTask(ctx context.Context, uid string) (commandbus.Task, error) {
	task, err := b.Bus.GetTask(ctx, uid)
	if err == nil {
		task.State = commandbus.StateDead
	}
	return task, err
}

func TestConversationInputOutlivesDeadLetterRetentionCatchesAWrongState(t *testing.T) {
	inv := []commandbus.Declaration{leaseAndRetryDecl()}
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return wrongRetentionStateBus{b} })
	bare := isolatedRun(func(t *testing.T) { t.Helper(); testConversationInputOutlivesDeadLetterRetention(t, open, inv) })
	if !bare.Failed() {
		t.Fatal("want the scenario to fail when GetTask reports Dead past the retention window")
	}
}

func TestConversationInputOutlivesDeadLetterRetentionCatchesAWrongClaim(t *testing.T) {
	inv := []commandbus.Declaration{leaseAndRetryDecl()}
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return wrongClaimBus{b} })
	bare := isolatedRun(func(t *testing.T) { t.Helper(); testConversationInputOutlivesDeadLetterRetention(t, open, inv) })
	if !bare.Failed() {
		t.Fatal("want the scenario to fail when Claim returns the wrong task past the retention window")
	}
}
