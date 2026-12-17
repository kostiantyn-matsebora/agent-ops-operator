package conformance

import (
	"context"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
)

// This file is the tester's own coverage of keyscoped.go's defensive
// branches (design conversation-inputs-on-convoy-queues, D3/D5): the two
// "this backend does not implement the optional interface" skips, and
// every scenario's own Fatalf, which only fires when a backend actually
// violates ClaimKey/Purge/ListKey's contract. Proving those branches means
// proving the conformance suite itself catches a non-compliant backend —
// so each test below wraps a real (memory) bus with ONE deliberate
// violation and asserts the matching scenario FAILS against it, never that
// it passes. fixedBusBacking and the wrapper types below hardcode a few of
// keyscoped.go's own internal key/command-id literals (e.g.
// "key-purge-kept", "key-listkey-stacked") — unavoidable white-box coupling
// to test a test-helper's own assertion lines from outside its package
// scope would not reach at all otherwise.

// fixedBusBacking swaps a real *memory.Backing's own Bus() for bus, while
// keeping Advance/LeaseDuration (promoted) pointed at the same store.
type fixedBusBacking struct {
	*memory.Backing
	bus commandbus.Bus
}

func (f fixedBusBacking) Bus() commandbus.Bus { return f.bus }

// brokenBacking returns an open func building a fresh memory-backed Backing
// — declaring exactly d, the one queue every scenario below drives — whose
// Bus() is wrapped by broken.
func brokenBacking(d commandbus.Declaration, broken func(commandbus.Bus) commandbus.Bus) func() Backing {
	return func() Backing {
		real := memory.New(memory.WithInventory([]commandbus.Declaration{d}))
		return fixedBusBacking{Backing: real, bus: broken(real.Bus())}
	}
}

// isolatedRun runs fn against a *testing.T of its own, detached from t's own
// pass/fail tree: a *testing.T created through t.Run shares its parent's
// failed flag, so a subtest's deliberate Fatal (proving a scenario catches a
// violation) would fail this whole package's test run right along with it.
// fn's own Fatal/FailNow calls runtime.Goexit, which only unwinds the
// goroutine it runs in, so running it in its own goroutine and waiting for
// that goroutine to finish lets the result be read back safely afterward.
func isolatedRun(fn func(t *testing.T)) *testing.T {
	bare := &testing.T{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(bare)
	}()
	<-done
	return bare
}

// assertScenarioCatches runs scenario in isolation against open/d and fails
// t if the scenario did NOT fail — it must catch the violation open's
// broken bus commits.
func assertScenarioCatches(t *testing.T, name string, scenario func(t *testing.T, open func() Backing, d commandbus.Declaration, queue commandbus.Queue), d commandbus.Declaration, open func() Backing) {
	t.Helper()
	bare := isolatedRun(func(bt *testing.T) { scenario(bt, open, d, d.Queue) })
	if !bare.Failed() {
		t.Fatalf("%s: want the scenario to fail against a non-compliant bus, it passed", name)
	}
}

const testKeyScopedQueue = commandbus.Queue("key-scoped-conformance")

func leaseAndRetryDecl() commandbus.Declaration {
	return commandbus.Declaration{Queue: testKeyScopedQueue, Kind: commandbus.KindDefault, Policy: commandbus.Policy{Attempts: 0}}
}

func handoverDecl() commandbus.Declaration {
	return commandbus.Declaration{Queue: testKeyScopedQueue, Kind: commandbus.KindDefault, Policy: commandbus.Policy{DeliveryTTL: time.Minute}}
}

// plainBus exposes only commandbus.Bus's own methods, hiding whatever
// optional interfaces (KeyClaimer, KeyLister) the wrapped concrete bus
// implements — covers claimKeyer's and keyLister's own t.Skip branches.
type plainBus struct{ commandbus.Bus }

func TestClaimKeyerSkipsOnABackendWithNoKeyClaimer(t *testing.T) {
	real := memory.New()
	bus := plainBus{real.Bus()}

	var inner *testing.T
	t.Run("probe", func(it *testing.T) {
		inner = it
		claimKeyer(it, bus)
		it.Fatal("unreachable: claimKeyer must skip before this line")
	})
	if inner == nil || !inner.Skipped() {
		t.Fatal("want claimKeyer to skip on a bus with no KeyClaimer")
	}
}

func TestKeyListerSkipsOnABackendWithNoKeyLister(t *testing.T) {
	real := memory.New()
	bus := plainBus{real.Bus()}

	var inner *testing.T
	t.Run("probe", func(it *testing.T) {
		inner = it
		keyLister(it, bus)
		it.Fatal("unreachable: keyLister must skip before this line")
	})
	if inner == nil || !inner.Skipped() {
		t.Fatal("want keyLister to skip on a bus with no KeyLister")
	}
}

// wrongKeyClaimBus ignores the requested key entirely, claiming whatever a
// plain Claim would hand out — breaks key-scoping at the claim itself.
type wrongKeyClaimBus struct{ commandbus.Bus }

func (b wrongKeyClaimBus) ClaimKey(ctx context.Context, queue commandbus.Queue, _ commandbus.Key, consumerID string) (commandbus.Task, error) {
	return b.Bus.Claim(ctx, queue, consumerID)
}

func TestKeyClaimIgnoresOtherKeysCatchesAClaimKeyThatIgnoresTheKey(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return wrongKeyClaimBus{b} })
	assertScenarioCatches(t, "wrong-claim", testKeyClaimIgnoresOtherKeys, leaseAndRetryDecl(), open)
}

// sideEffectClaimKeyBus claims the requested key correctly, through the
// real ClaimKey, but also reaches past it and claims the next task of ANY
// key — exactly the leak testKeyClaimIgnoresOtherKeys's second check is
// about.
type sideEffectClaimKeyBus struct{ commandbus.Bus }

func (b sideEffectClaimKeyBus) ClaimKey(ctx context.Context, queue commandbus.Queue, key commandbus.Key, consumerID string) (commandbus.Task, error) {
	task, err := b.Bus.(commandbus.KeyClaimer).ClaimKey(ctx, queue, key, consumerID) //nolint:forcetypeassert // test-only wrapper over the real memory bus, which always implements it
	if err == nil {
		_, _ = b.Bus.Claim(ctx, queue, "spy")
	}
	return task, err
}

func TestKeyClaimIgnoresOtherKeysCatchesASideEffectOnAnotherKey(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return sideEffectClaimKeyBus{b} })
	assertScenarioCatches(t, "side-effect-claim", testKeyClaimIgnoresOtherKeys, leaseAndRetryDecl(), open)
}

// emptyClaimKeyBus always reports a fabricated, wrong task with no error.
type emptyClaimKeyBus struct{ commandbus.Bus }

func (emptyClaimKeyBus) ClaimKey(context.Context, commandbus.Queue, commandbus.Key, string) (commandbus.Task, error) {
	return commandbus.Task{UID: "wrong-uid"}, nil
}

func TestKeyClaimOneInFlightPerKeyCatchesAWrongFirstClaim(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return emptyClaimKeyBus{b} })
	assertScenarioCatches(t, "wrong-first-claim", testKeyClaimOneInFlightPerKey, leaseAndRetryDecl(), open)
}

// succeedsFromSecondCallBus forwards its first ClaimKey call to the real
// bus, then fabricates a successful claim on every later call regardless of
// whether the key is still running — breaks the "one in flight per key"
// exclusivity a racing second ClaimKey must be refused by.
type succeedsFromSecondCallBus struct {
	commandbus.Bus
	calls *int
}

func (b succeedsFromSecondCallBus) ClaimKey(ctx context.Context, queue commandbus.Queue, key commandbus.Key, consumerID string) (commandbus.Task, error) {
	*b.calls++
	if *b.calls == 1 {
		return b.Bus.(commandbus.KeyClaimer).ClaimKey(ctx, queue, key, consumerID) //nolint:forcetypeassert // test-only wrapper
	}
	return commandbus.Task{UID: "fabricated-racing-claim"}, nil
}

func TestKeyClaimOneInFlightPerKeyCatchesARacingSecondClaimThatSucceeds(t *testing.T) {
	calls := 0
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return succeedsFromSecondCallBus{Bus: b, calls: &calls} })
	assertScenarioCatches(t, "racing-claim-succeeds", testKeyClaimOneInFlightPerKey, leaseAndRetryDecl(), open)
}

// wrongUIDOnThirdCallBus forwards every ClaimKey call to the real bus, but
// corrupts the UID of the third call's result — the claim taken AFTER the
// first task is settled, which must hand over the second task.
type wrongUIDOnThirdCallBus struct {
	commandbus.Bus
	calls *int
}

func (b wrongUIDOnThirdCallBus) ClaimKey(ctx context.Context, queue commandbus.Queue, key commandbus.Key, consumerID string) (commandbus.Task, error) {
	*b.calls++
	task, err := b.Bus.(commandbus.KeyClaimer).ClaimKey(ctx, queue, key, consumerID) //nolint:forcetypeassert // test-only wrapper
	if *b.calls == 3 && err == nil {
		task.UID = "wrong-uid-after-settle"
	}
	return task, err
}

func TestKeyClaimOneInFlightPerKeyCatchesAWrongClaimAfterSettle(t *testing.T) {
	calls := 0
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return wrongUIDOnThirdCallBus{Bus: b, calls: &calls} })
	assertScenarioCatches(t, "wrong-claim-after-settle", testKeyClaimOneInFlightPerKey, leaseAndRetryDecl(), open)
}

// alwaysSucceedsKeyClaimBus never refuses ClaimKey, even on a hand-over
// queue — the refusal testClaimKeyNeedsNonHandover is about.
type alwaysSucceedsKeyClaimBus struct{ commandbus.Bus }

func (alwaysSucceedsKeyClaimBus) ClaimKey(context.Context, commandbus.Queue, commandbus.Key, string) (commandbus.Task, error) {
	return commandbus.Task{UID: "fabricated"}, nil
}

func TestClaimKeyNeedsNonHandoverCatchesAClaimKeyThatSucceedsOnAHandoverQueue(t *testing.T) {
	open := brokenBacking(handoverDecl(), func(b commandbus.Bus) commandbus.Bus { return alwaysSucceedsKeyClaimBus{b} })
	assertScenarioCatches(t, "claimkey-on-handover-succeeds", testClaimKeyNeedsNonHandover, handoverDecl(), open)
}

// noopPurgeBus never actually discards anything.
type noopPurgeBus struct{ commandbus.Bus }

func (noopPurgeBus) Purge(context.Context, commandbus.Queue, commandbus.Key) error { return nil }

func TestPurgeDiscardsWaitingTasksCatchesANoopPurge(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return noopPurgeBus{b} })
	assertScenarioCatches(t, "noop-purge", testPurgeDiscardsWaitingTasks, leaseAndRetryDecl(), open)
}

// purgeLeavesPendingStatsBus genuinely purges key, but also slips an
// unrelated task onto the queue right after — proving Stats.Pending alone,
// unlike GetTask, cannot be trusted to prove nothing of key's own was left
// behind if a backend's Purge updates one but not the other.
type purgeLeavesPendingStatsBus struct{ commandbus.Bus }

func (b purgeLeavesPendingStatsBus) Purge(ctx context.Context, queue commandbus.Queue, key commandbus.Key) error {
	if err := b.Bus.Purge(ctx, queue, key); err != nil {
		return err
	}
	_, err := b.Bus.Submit(ctx, commandbus.SubmitRequest{
		Queue: queue, Kind: commandbus.KindDefault,
		CommandID: "cmd-purge-stats-decoy", Key: "key-purge-stats-decoy", Payload: []byte("payload"),
	})
	return err
}

func TestPurgeDiscardsWaitingTasksCatchesStatsStillCountingAfterPurge(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return purgeLeavesPendingStatsBus{b} })
	assertScenarioCatches(t, "purge-leaves-pending-stats", testPurgeDiscardsWaitingTasks, leaseAndRetryDecl(), open)
}

// overBroadPurgeBus purges the requested key correctly, then also purges
// "key-purge-kept" — the unrelated key testPurgeLeavesOtherKeysAlone always
// submits under that literal name.
type overBroadPurgeBus struct{ commandbus.Bus }

func (b overBroadPurgeBus) Purge(ctx context.Context, queue commandbus.Queue, key commandbus.Key) error {
	if err := b.Bus.Purge(ctx, queue, key); err != nil {
		return err
	}
	return b.Bus.Purge(ctx, queue, "key-purge-kept")
}

func TestPurgeLeavesOtherKeysAloneCatchesAnOverBroadPurge(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return overBroadPurgeBus{b} })
	assertScenarioCatches(t, "over-broad-purge", testPurgeLeavesOtherKeysAlone, leaseAndRetryDecl(), open)
}

func TestPurgeLeavesOtherKeysAloneCatchesANoopPurge(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return noopPurgeBus{b} })
	assertScenarioCatches(t, "noop-purge-other-keys", testPurgeLeavesOtherKeysAlone, leaseAndRetryDecl(), open)
}

func TestPurgeRecordsNoSuccessCatchesANoopPurgeResubmit(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return noopPurgeBus{b} })
	assertScenarioCatches(t, "noop-purge-resubmit", testPurgeRecordsNoSuccess, leaseAndRetryDecl(), open)
}

// secondSubmitWrongStateBus forwards every Submit to the real bus, then
// corrupts the SECOND call's reported state — the resubmit after a purge,
// which must come back Queued, never anything that looks settled.
type secondSubmitWrongStateBus struct {
	commandbus.Bus
	calls *int
}

func (b secondSubmitWrongStateBus) Submit(ctx context.Context, req commandbus.SubmitRequest) (commandbus.Task, error) {
	*b.calls++
	task, err := b.Bus.Submit(ctx, req)
	if *b.calls == 2 && err == nil {
		task.State = commandbus.StateDead
	}
	return task, err
}

func TestPurgeRecordsNoSuccessCatchesAWrongResubmitState(t *testing.T) {
	calls := 0
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return secondSubmitWrongStateBus{Bus: b, calls: &calls} })
	assertScenarioCatches(t, "wrong-resubmit-state", testPurgeRecordsNoSuccess, leaseAndRetryDecl(), open)
}

// wrongClaimBus always reports a fabricated, wrong task with no error,
// regardless of the queue's real head.
type wrongClaimBus struct{ commandbus.Bus }

func (wrongClaimBus) Claim(context.Context, commandbus.Queue, string) (commandbus.Task, error) {
	return commandbus.Task{UID: "wrong-head"}, nil
}

// ListKey must still forward to the real bus, or this wrapper's own use
// below (ListKeySeesEveryTaskBehindAnUnsettledHead needs KeyLister) would
// skip instead of reaching the Claim-mismatch Fatalf this test is about.
func (b wrongClaimBus) ListKey(ctx context.Context, queue commandbus.Queue, key commandbus.Key) ([]commandbus.Task, error) {
	return b.Bus.(commandbus.KeyLister).ListKey(ctx, queue, key) //nolint:forcetypeassert // test-only wrapper
}

func TestListKeySeesEveryTaskBehindAnUnsettledHeadCatchesAWrongClaim(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return wrongClaimBus{b} })
	assertScenarioCatches(t, "wrong-claim-head", testListKeySeesEveryTaskBehindAnUnsettledHead, leaseAndRetryDecl(), open)
}

// leakyPeekBus forwards Peek to the real bus but always adds one fabricated
// entry under "key-listkey-stacked" — the key
// testListKeySeesEveryTaskBehindAnUnsettledHead submits under, so its own
// "Peek must hide a running head" check sees a leak.
type leakyPeekBus struct{ commandbus.Bus }

func (b leakyPeekBus) Peek(ctx context.Context, queue commandbus.Queue, limit int) ([]commandbus.Task, error) {
	peeked, err := b.Bus.Peek(ctx, queue, limit)
	if err != nil {
		return nil, err
	}
	return append(peeked, commandbus.Task{Key: "key-listkey-stacked"}), nil
}

func (b leakyPeekBus) ListKey(ctx context.Context, queue commandbus.Queue, key commandbus.Key) ([]commandbus.Task, error) {
	return b.Bus.(commandbus.KeyLister).ListKey(ctx, queue, key) //nolint:forcetypeassert // test-only wrapper
}

func TestListKeySeesEveryTaskBehindAnUnsettledHeadCatchesALeakyPeek(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return leakyPeekBus{b} })
	assertScenarioCatches(t, "leaky-peek", testListKeySeesEveryTaskBehindAnUnsettledHead, leaseAndRetryDecl(), open)
}

// droppingListKeyBus forwards ListKey to the real bus, then drops its
// second entry — breaking "every task behind the head" into "only the
// head".
type droppingListKeyBus struct{ commandbus.Bus }

func (b droppingListKeyBus) ListKey(ctx context.Context, queue commandbus.Queue, key commandbus.Key) ([]commandbus.Task, error) {
	real, err := b.Bus.(commandbus.KeyLister).ListKey(ctx, queue, key) //nolint:forcetypeassert // test-only wrapper
	if err != nil || len(real) == 0 {
		return real, err
	}
	return real[:1], nil
}

func TestListKeySeesEveryTaskBehindAnUnsettledHeadCatchesADroppedTask(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return droppingListKeyBus{b} })
	assertScenarioCatches(t, "dropped-task", testListKeySeesEveryTaskBehindAnUnsettledHead, leaseAndRetryDecl(), open)
}

// reorderedListKeyBus forwards ListKey to the real bus but swaps its two
// entries — breaking line order without changing the count.
type reorderedListKeyBus struct{ commandbus.Bus }

func (b reorderedListKeyBus) ListKey(ctx context.Context, queue commandbus.Queue, key commandbus.Key) ([]commandbus.Task, error) {
	real, err := b.Bus.(commandbus.KeyLister).ListKey(ctx, queue, key) //nolint:forcetypeassert // test-only wrapper
	if err != nil || len(real) != 2 {
		return real, err
	}
	return []commandbus.Task{real[1], real[0]}, nil
}

func TestListKeySeesEveryTaskBehindAnUnsettledHeadCatchesWrongOrder(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return reorderedListKeyBus{b} })
	assertScenarioCatches(t, "wrong-order", testListKeySeesEveryTaskBehindAnUnsettledHead, leaseAndRetryDecl(), open)
}

// wrongStateListKeyBus forwards ListKey to the real bus but overwrites the
// head's own reported state — breaking "the running head still reads
// Running" without changing count or order.
type wrongStateListKeyBus struct{ commandbus.Bus }

func (b wrongStateListKeyBus) ListKey(ctx context.Context, queue commandbus.Queue, key commandbus.Key) ([]commandbus.Task, error) {
	real, err := b.Bus.(commandbus.KeyLister).ListKey(ctx, queue, key) //nolint:forcetypeassert // test-only wrapper
	if err != nil || len(real) == 0 {
		return real, err
	}
	real[0].State = commandbus.StateQueued
	return real, nil
}

func TestListKeySeesEveryTaskBehindAnUnsettledHeadCatchesWrongHeadState(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return wrongStateListKeyBus{b} })
	assertScenarioCatches(t, "wrong-head-state", testListKeySeesEveryTaskBehindAnUnsettledHead, leaseAndRetryDecl(), open)
}

// includesSucceededListKeyBus remembers the UID of its last Submit, then
// re-appends a fabricated succeeded task under that UID to ListKey's real
// (correctly filtered) result — proving the scenario actually looks at
// what ListKey returns, rather than at whether ListKey was merely called.
type includesSucceededListKeyBus struct {
	commandbus.Bus
	lastUID *string
}

func (b includesSucceededListKeyBus) Submit(ctx context.Context, req commandbus.SubmitRequest) (commandbus.Task, error) {
	task, err := b.Bus.Submit(ctx, req)
	if err == nil {
		*b.lastUID = task.UID
	}
	return task, err
}

func (b includesSucceededListKeyBus) ListKey(ctx context.Context, queue commandbus.Queue, key commandbus.Key) ([]commandbus.Task, error) {
	real, err := b.Bus.(commandbus.KeyLister).ListKey(ctx, queue, key) //nolint:forcetypeassert // test-only wrapper
	if err != nil {
		return real, err
	}
	if *b.lastUID != "" {
		real = append(real, commandbus.Task{UID: *b.lastUID, State: commandbus.StateSucceeded})
	}
	return real, nil
}

func TestListKeyExcludesASucceededTaskCatchesALeakedSucceededTask(t *testing.T) {
	lastUID := ""
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return includesSucceededListKeyBus{Bus: b, lastUID: &lastUID} })
	assertScenarioCatches(t, "leaked-succeeded-task", testListKeyExcludesASucceededTask, leaseAndRetryDecl(), open)
}

// leaksOtherKeyListKeyBus forwards ListKey to the real bus but always adds
// one fabricated entry under an unrelated key — breaking key-scoping on the
// read side, the ListKey mirror of testKeyClaimIgnoresOtherKeys.
type leaksOtherKeyListKeyBus struct{ commandbus.Bus }

func (b leaksOtherKeyListKeyBus) ListKey(ctx context.Context, queue commandbus.Queue, key commandbus.Key) ([]commandbus.Task, error) {
	real, err := b.Bus.(commandbus.KeyLister).ListKey(ctx, queue, key) //nolint:forcetypeassert // test-only wrapper
	if err != nil {
		return real, err
	}
	return append(real, commandbus.Task{UID: "leaked-other-key-task"}), nil
}

func TestListKeyIgnoresOtherKeysCatchesALeak(t *testing.T) {
	open := brokenBacking(leaseAndRetryDecl(), func(b commandbus.Bus) commandbus.Bus { return leaksOtherKeyListKeyBus{b} })
	assertScenarioCatches(t, "leaked-other-key", testListKeyIgnoresOtherKeys, leaseAndRetryDecl(), open)
}
