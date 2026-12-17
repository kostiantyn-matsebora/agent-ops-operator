package conformance

import (
	"context"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
)

// This file is the tester's own coverage of scenarios.go's and handover.go's
// defensive Fatalf branches, which only fire when a backend violates the
// contract — the same "wrap a real bus with one deliberate violation, assert
// the scenario catches it" technique keyscoped_test.go uses, and the same
// helpers (brokenBacking, assertScenarioCatches, leaseAndRetryDecl).

// wrongAttemptClaimBus forwards Claim to the real bus but corrupts the
// reported Attempt — testUnboundedAttemptsNeverGoesDead's own proof that the
// retry counter itself advances one round at a time.
type wrongAttemptClaimBus struct{ commandbus.Bus }

func (b wrongAttemptClaimBus) Claim(ctx context.Context, queue commandbus.Queue, consumerID string) (commandbus.Task, error) {
	task, err := b.Bus.Claim(ctx, queue, consumerID)
	if err == nil {
		task.Attempt = 999
	}
	return task, err
}

func TestUnboundedAttemptsNeverGoesDeadCatchesAWrongClaimedUID(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return wrongClaimBus{b} })
	assertScenarioCatches(t, "wrong-claimed-uid", testUnboundedAttemptsNeverGoesDead, leaseAndRetryDecl(), open)
}

func TestUnboundedAttemptsNeverGoesDeadCatchesAWrongAttemptCounter(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return wrongAttemptClaimBus{b} })
	assertScenarioCatches(t, "wrong-attempt-counter", testUnboundedAttemptsNeverGoesDead, leaseAndRetryDecl(), open)
}

// wrongFinalStateBus forwards GetTask to the real bus but reports Dead
// regardless of the task's real state — breaking the "unbounded attempts
// never go Dead" promise only at its very last check.
type wrongFinalStateBus struct{ commandbus.Bus }

func (b wrongFinalStateBus) GetTask(ctx context.Context, uid string) (commandbus.Task, error) {
	task, err := b.Bus.GetTask(ctx, uid)
	if err == nil {
		task.State = commandbus.StateDead
	}
	return task, err
}

func TestUnboundedAttemptsNeverGoesDeadCatchesAWrongFinalState(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return wrongFinalStateBus{b} })
	assertScenarioCatches(t, "wrong-final-state", testUnboundedAttemptsNeverGoesDead, leaseAndRetryDecl(), open)
}

// wrongPeekBus forwards Peek to the real bus but corrupts one field a
// caller trusts to prove "unclaimed" — testPeekWorksOnAnyQueue's own check.
type wrongPeekBus struct{ commandbus.Bus }

func (b wrongPeekBus) Peek(ctx context.Context, queue commandbus.Queue, limit int) ([]commandbus.Task, error) {
	peeked, err := b.Bus.Peek(ctx, queue, limit)
	if err != nil || len(peeked) == 0 {
		return peeked, err
	}
	peeked[0].State = commandbus.StateRunning
	return peeked, nil
}

func TestPeekWorksOnAnyQueueCatchesAWrongPeekedState(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return wrongPeekBus{b} })
	assertScenarioCatches(t, "wrong-peeked-state", testPeekWorksOnAnyQueue, leaseAndRetryDecl(), open)
}

func TestPeekWorksOnAnyQueueCatchesAWrongClaimAfterPeek(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return wrongClaimBus{b} })
	assertScenarioCatches(t, "wrong-claim-after-peek", testPeekWorksOnAnyQueue, leaseAndRetryDecl(), open)
}
