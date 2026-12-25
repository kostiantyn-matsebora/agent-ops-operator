// Package conformance is the one suite every command.Transport backend must
// pass to exist (design D-14 of openspec/changes/async-command-bus/,
// mirroring internal/state/conformance's own role for the state store): a
// handful of scenarios, each written once against the contract, walked
// once per entry of command.DefaultInventory so a declared queue cannot
// be left untested — and, if the inventory ever grows in a shape this
// package does not know how to drive, Run fails loudly naming the queue
// rather than silently skipping it (sampleQueue below).
package conformance

import (
	"testing"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/entrylog"
)

// Backing is a fresh, isolated instance of a backend's durable state, kept
// alive for one scenario's whole body. Transport returns an independent handle onto
// it: calling it more than once is how the suite proves a claim completes
// through a handle other than the one that claimed it. Advance moves the
// backing's time forward by d, so a scenario can pass a backoff, a lease or a
// TTL: a backend with a virtual clock jumps it, one with a real broker waits.
type Backing interface {
	Transport() command.Transport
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
// of command.DefaultInventory(). open must return a fresh, independent
// Backing on every call — scenarios rely on that for isolation between
// each other, and open a second one themselves where a scenario needs a
// second, unrelated queue.
func Run(t *testing.T, open func() Backing) {
	t.Helper()
	RunInventory(t, open, command.DefaultInventory())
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
func RunInventory(t *testing.T, open func() Backing, inv []command.Declaration) {
	t.Helper()
	for _, d := range inv {
		name := string(d.Queue)
		if d.Kind != command.KindDefault {
			name += "/" + string(d.Kind)
		}
		t.Run(name, func(t *testing.T) { runDeclaration(t, open, d) })
	}
	t.Run("acknowledge needs a hand-over queue", func(t *testing.T) { testAcknowledgeNeedsHandover(t, open) })
	t.Run("gap-free resumable feed", func(t *testing.T) { testGapFreeResumableFeed(t, open) })
}

// runDeclaration drives every scenario that applies to one declared queue.
func runDeclaration(t *testing.T, open func() Backing, d command.Declaration) {
	t.Helper()
	queue := sampleQueue(t, d)
	for _, sc := range declarationScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			if sc.retryOnly && d.Policy.DeliveryTTL > 0 {
				t.Skip("a hand-over queue (design D-17) has no retry, no backoff and no lease redelivery")
			}
			if sc.boundedOnly && d.Policy.NeverDrop {
				t.Skip("a NeverDrop queue never ends a task dead")
			}
			sc.run(t, open, d, queue)
		})
	}
	if d.Policy.NeverDrop {
		for _, sc := range neverDropScenarios() {
			t.Run("neverdrop/"+sc.name, func(t *testing.T) { sc.run(t, open, d, queue) })
		}
	}
	if d.Policy.DeliveryTTL > 0 {
		for _, sc := range handoverScenarios() {
			t.Run("handover/"+sc.name, func(t *testing.T) { sc.run(t, open, d, queue) })
		}
	}
}

// sampleQueue names the concrete runtime Queue the suite submits to for
// Declaration d. "out" is command's own sentinel for the parametrized
// out.<channel> family, one queue per Channel resource (see command.OutQueue); every other queue
// name is used literally. A Declaration this switch does not recognize is
// a queue genuinely left unwired — named in the failure, not skipped.
func sampleQueue(t *testing.T, d command.Declaration) command.Queue {
	t.Helper()
	switch d.Queue {
	case command.OutFamily:
		return command.OutQueue("conformance")
	case command.QueueConversation, command.QueueSignal, command.QueueConversationInput:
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
	// boundedOnly marks a scenario about a task ending dead, or being listed or
	// counted dead, which a NeverDrop queue never does.
	boundedOnly bool
	run         func(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue)
}

// declarationScenarios returns the table fresh each call, so no package-level state exists.
func declarationScenarios() []declarationScenario {
	return []declarationScenario{
		{name: "durable accept", run: testDurableAccept},
		{name: "idempotent submit", run: testIdempotentSubmit},
		{name: "dedup across every state", run: testDedupAcrossEveryState},
		{name: "park then release", boundedOnly: true, run: testParkThenRelease},
		{name: "FIFO with a retry keeping its place", retryOnly: true, run: testFIFOWithRetryKeepingPlace},
		{name: "serialization per key under parallel consumers", run: testSerializationPerKeyUnderParallelConsumers},
		{name: "lease completion through a second handle", run: testLeaseCompletionThroughASecondHandle},
		{name: "running lists held leases through a second handle", retryOnly: true, run: testRunningListsHeldLeases},
		{name: "lease-lapse redelivery", retryOnly: true, run: testLeaseLapseRedelivery},
		{name: "lease-lapse expires under a short TTL", retryOnly: true, run: testLeaseLapseExpiresUnderAShortTTL},
		{name: "bounded retry into dead", boundedOnly: true, run: testBoundedRetryIntoDead},
		{name: "TTL expiry counts as settled", run: testTTLExpiryCountsAsSettled},
		{name: "dead-letter listing", boundedOnly: true, run: testDeadLetterListing},
		{name: "per-queue statistics", boundedOnly: true, run: testPerQueueStatistics},
		{name: "per-invocation in-flight cap", run: testPerInvocationInFlightCap},
		{name: "running resumes after a command id", retryOnly: true, run: testRunningResumesAfterACommandID},
		{name: "nothing is rewritten", retryOnly: true, run: testNothingIsRewritten},
		{name: "a submit is one write under a racing consumer", run: testSubmitIsOneWriteUnderARacingConsumer},
		{name: "state folds from the entries", retryOnly: true, run: testStateFoldsFromEntries},
		{name: "a lapsed lease redelivers with no write", retryOnly: true, run: testLapsedLeaseRedeliversWithNoWrite},
		{name: "a key-scoped claim never returns another key's message", run: testClaimKeyIsKeyScoped},
		{name: "a waiting key-scoped claim is handed a message submitted for its key", run: testClaimKeyWakesOnASubmit},
		{name: "a key's waiting read lists its unsettled messages in order and changes nothing", run: testWaitingKeyListsOneKey},
		{name: "a purge discards one key and records no success", run: testPurgeIsKeyScoped},
		{name: "a purge removes a held task of its key", run: testPurgeRemovesAHeldTask},
	}
}
