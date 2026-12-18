// Package conformance is the one suite every commandbus.Bus backend must
// pass to exist (design D-14 of openspec/changes/async-command-bus/,
// mirroring internal/state/conformance's own role for the state store): a
// handful of scenarios, each written once against the contract, walked
// once per entry of commandbus.DefaultInventory so a declared queue cannot
// be left untested — and, if the inventory ever grows in a shape this
// package does not know how to drive, Run fails loudly naming the queue
// rather than silently skipping it (sampleQueue below).
package conformance

import (
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/entrylog"
)

// Backing is a fresh, isolated instance of a backend's durable state, kept
// alive for one scenario's whole body. Bus returns an independent handle onto
// it: calling it more than once is how the suite proves a claim completes
// through a handle other than the one that claimed it. Advance moves the
// backing's time forward by d, so a scenario can pass a backoff, a lease or a
// TTL: a backend with a virtual clock jumps it, one with a real broker waits.
type Backing interface {
	Bus() commandbus.Bus
	Advance(d time.Duration)
	// LeaseDuration reports how long this backing's Claim leases run before a
	// lapse, bus-wide, so the lease-lapse scenarios advance exactly past it.
	LeaseDuration() time.Duration
}

// scenarioTimeout bounds every blocking call (chiefly Claim) a scenario
// makes — long enough for a slow CI runner, short enough that a genuine
// deadlock fails the test instead of hanging the suite.
const scenarioTimeout = 5 * time.Second

// Run drives every scenario in this package against open, once per entry
// of commandbus.DefaultInventory(). open must return a fresh, independent
// Backing on every call — scenarios rely on that for isolation between
// each other, and open a second one themselves where a scenario needs a
// second, unrelated queue.
func Run(t *testing.T, open func() Backing) {
	t.Helper()
	RunInventory(t, open, commandbus.DefaultInventory())
}

// LogBacking is what a backend that keeps its queue as an append-only log
// adds. The scenarios about the log itself run only against one.
type LogBacking interface {
	Entries() []entrylog.Entry
	Compact()
}

// CapBacking marks a backend that enforces a queue's per-invocation in-flight cap.
type CapBacking interface{ EnforcesInvocationCap() }

func logOf(t *testing.T, b Backing) LogBacking {
	t.Helper()
	lb, ok := b.(LogBacking)
	if !ok {
		t.Skip("this backend keeps no entry log")
	}
	return lb
}

// RunInventory is Run over a given inventory, so a backend whose timers are
// real can run the suite with short durations.
func RunInventory(t *testing.T, open func() Backing, inv []commandbus.Declaration) {
	t.Helper()
	for _, d := range inv {
		d := d
		name := string(d.Queue)
		if d.Kind != commandbus.KindDefault {
			name += "/" + string(d.Kind)
		}
		t.Run(name, func(t *testing.T) { runDeclaration(t, open, d) })
	}
	t.Run("acknowledge needs a hand-over queue", func(t *testing.T) { testAcknowledgeNeedsHandover(t, open) })
	t.Run("gap-free resumable feed", func(t *testing.T) { testGapFreeResumableFeed(t, open) })
	t.Run("conversation input outlives the dead-letter retention window", func(t *testing.T) {
		testConversationInputOutlivesDeadLetterRetention(t, open, inv)
	})
}

// runDeclaration drives every scenario that applies to one declared queue.
func runDeclaration(t *testing.T, open func() Backing, d commandbus.Declaration) {
	queue := sampleQueue(t, d)
	for _, sc := range declarationScenarios {
		sc := sc
		t.Run(sc.name, func(t *testing.T) {
			if sc.retryOnly && d.Policy.DeliveryTTL > 0 {
				t.Skip("a hand-over queue (design D-17) has no retry, no backoff and no lease redelivery")
			}
			sc.run(t, open, d, queue)
		})
	}
	if d.Policy.DeliveryTTL > 0 {
		for _, sc := range handoverScenarios {
			sc := sc
			t.Run("handover/"+sc.name, func(t *testing.T) { sc.run(t, open, d, queue) })
		}
	}
}

// sampleQueue names the concrete runtime Queue the suite submits to for
// Declaration d. "out" is commandbus's own sentinel for the parametrized
// out.<channel> family, one queue per Channel resource (see commandbus.OutQueue); every other queue
// name is used literally. A Declaration this switch does not recognize is
// a queue genuinely left unwired — named in the failure, not skipped.
func sampleQueue(t *testing.T, d commandbus.Declaration) commandbus.Queue {
	t.Helper()
	switch d.Queue {
	case commandbus.OutFamily:
		return commandbus.OutQueue("conformance")
	case "conv", "in.signal", "in.conversation":
		return d.Queue
	default:
		t.Fatalf("conformance: DefaultInventory declares queue %q kind %q, which sampleQueue does not know how to drive — add it here", d.Queue, d.Kind)
		return ""
	}
}

// declarationScenario is one scenario the suite runs once per declared
// queue.
type declarationScenario struct {
	name string
	// retryOnly marks a scenario about attempts, backoff or lease redelivery,
	// which a hand-over queue does not have.
	retryOnly bool
	run       func(t *testing.T, open func() Backing, d commandbus.Declaration, queue commandbus.Queue)
}

var declarationScenarios = []declarationScenario{
	{name: "durable accept", run: testDurableAccept},
	{name: "idempotent submit", run: testIdempotentSubmit},
	{name: "dedup across every state", run: testDedupAcrossEveryState},
	{name: "park then release", run: testParkThenRelease},
	{name: "FIFO with a retry keeping its place", retryOnly: true, run: testFIFOWithRetryKeepingPlace},
	{name: "serialization per key under parallel consumers", run: testSerializationPerKeyUnderParallelConsumers},
	{name: "lease completion through a second handle", run: testLeaseCompletionThroughASecondHandle},
	{name: "running lists held leases through a second handle", retryOnly: true, run: testRunningListsHeldLeases},
	{name: "lease-lapse redelivery", retryOnly: true, run: testLeaseLapseRedelivery},
	{name: "lease-lapse expires under a short TTL", retryOnly: true, run: testLeaseLapseExpiresUnderAShortTTL},
	{name: "bounded retry into dead", run: testBoundedRetryIntoDead},
	{name: "unbounded attempts never go dead", retryOnly: true, run: testUnboundedAttemptsNeverGoesDead},
	{name: "TTL expiry counts as settled", run: testTTLExpiryCountsAsSettled},
	{name: "dead-letter listing", run: testDeadLetterListing},
	{name: "per-queue statistics", run: testPerQueueStatistics},
	{name: "per-invocation in-flight cap", run: testPerInvocationInFlightCap},
	{name: "running resumes after a command id", retryOnly: true, run: testRunningResumesAfterACommandID},
	{name: "nothing is rewritten", retryOnly: true, run: testNothingIsRewritten},
	{name: "a submit is one write under a racing consumer", run: testSubmitIsOneWriteUnderARacingConsumer},
	{name: "state folds from the entries", retryOnly: true, run: testStateFoldsFromEntries},
	{name: "a lapsed lease redelivers with no write", retryOnly: true, run: testLapsedLeaseRedeliversWithNoWrite},
	{name: "a key-scoped claim ignores other keys", run: testKeyClaimIgnoresOtherKeys},
	{name: "a key-scoped claim allows one task in flight per key", run: testKeyClaimOneInFlightPerKey},
	{name: "ClaimKey is refused on a hand-over queue", run: testClaimKeyNeedsNonHandover},
	{name: "a purge discards the key's waiting tasks", run: testPurgeDiscardsWaitingTasks},
	{name: "a purge leaves other keys untouched", run: testPurgeLeavesOtherKeysAlone},
	{name: "a purge records no success, a resubmit is fresh", run: testPurgeRecordsNoSuccess},
	{name: "a purge of an empty key is a no-op", run: testPurgeOfAnEmptyKeyIsANoOp},
	{name: "Peek works on any queue, not only a hand-over one", run: testPeekWorksOnAnyQueue},
	{name: "ListKey sees every task behind an unsettled head", run: testListKeySeesEveryTaskBehindAnUnsettledHead},
	{name: "ListKey excludes a succeeded task", run: testListKeyExcludesASucceededTask},
	{name: "dead letters name the key and a lapsed lease", retryOnly: true, run: testDeadLettersNameTheKeyAndTheLapse},
	{name: "ListKey ignores other keys", run: testListKeyIgnoresOtherKeys},
	{name: "a release makes the task claimable at once", retryOnly: true, run: testReleaseMakesTheTaskClaimableAtOnce},
	{name: "releasing the last attempt dead-letters", retryOnly: true, run: testReleaseOfTheLastAttemptGoesDead},
	{name: "renewals keep a lease beyond one lease", retryOnly: true, run: testRenewKeepsTheLeaseBeyondOneLease},
}
