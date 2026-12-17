package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// legacyConv builds a fixture with legacy inputs on the record's own
// deprecated Spec.Inputs field — the shape a pre-upgrade replica wrote,
// the same pattern claim_unit_test.go's own fixtures use (e.g.
// TestRunReplyIsEnqueuedBeforeAnInputReceivedAfterItFinished).
func legacyConv(name string, inputs ...agentopsv1alpha1.InputItem) *agentopsv1alpha1.Conversation {
	c := claimTestConv(name)
	c.Spec.Inputs = inputs //nolint:staticcheck // the fixture deliberately seeds the legacy field this sweeper migrates
	return c
}

// TestLegacySweepMovesEachLegacyInputOnceAndClearsTheRecord is task 4.1's
// own first case: two legacy inputs on one record both reach the queue, in
// order, and the record is left carrying neither.
func TestLegacySweepMovesEachLegacyInputOnceAndClearsTheRecord(t *testing.T) {
	conv := legacyConv("conv-1",
		agentopsv1alpha1.InputItem{ID: "i1", Type: agentopsv1alpha1.InputTask, Payload: "first"},
		agentopsv1alpha1.InputItem{ID: "i2", Type: agentopsv1alpha1.InputTask, Payload: "second"},
	)
	c := fakeClaimClient(t, conv).Build()
	bus := memory.Open()
	s := &LegacyInputSweeper{Conversations: claimStore(c), Bus: bus}

	n, err := s.Sweep(context.Background())
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if n != 2 {
		t.Fatalf("moved %d inputs, want 2", n)
	}

	rec := claimRec(t, s.Conversations, "conv-1")
	if len(rec.Inputs) != 0 { //nolint:staticcheck // asserting the swept record's legacy field is empty
		t.Fatalf("the record still carries legacy inputs: %+v", rec.Inputs) //nolint:staticcheck // same assertion
	}

	// Only the head of the key is visible until it settles (convinput.Waiting's
	// own documented limitation), so drain it to prove the second reached the
	// queue too, in order.
	got := queuedInputs(t, bus, "conv-1")
	if len(got) != 1 || got[0].ID != "i1" {
		t.Fatalf("head of the queue = %+v, want i1", got)
	}
	drainHeadInput(t, bus, "conv-1")
	got = queuedInputs(t, bus, "conv-1")
	if len(got) != 1 || got[0].ID != "i2" {
		t.Fatalf("second input after draining the head = %+v, want i2", got)
	}
}

// TestLegacySweepOnTheNextTickMovesAnInputAppendedAfterTheFirst is task
// 4.1's own second case: an old replica mid-rollout still appends to the
// record between two ticks, and the sweep catches it on the later one — it
// runs on a TIMER, not once, for exactly this reason (design D11).
func TestLegacySweepOnTheNextTickMovesAnInputAppendedAfterTheFirst(t *testing.T) {
	conv := legacyConv("conv-1", agentopsv1alpha1.InputItem{ID: "i1", Type: agentopsv1alpha1.InputTask, Payload: "first"})
	c := fakeClaimClient(t, conv).Build()
	bus := memory.Open()
	s := &LegacyInputSweeper{Conversations: claimStore(c), Bus: bus}

	if _, err := s.Sweep(context.Background()); err != nil {
		t.Fatalf("first sweep: %v", err)
	}
	rec := claimRec(t, s.Conversations, "conv-1")
	if len(rec.Inputs) != 0 { //nolint:staticcheck // asserting the swept record's legacy field is empty
		t.Fatalf("the record still carries i1 after the first sweep: %+v", rec.Inputs) //nolint:staticcheck // same assertion
	}

	// A straggling old replica appends directly to the record, same as it
	// does in production — the sweeper never writes this field itself
	// except to clear it.
	if _, err := state.Mutate(context.Background(), s.Conversations, state.Key("conv-1"), func(r *state.ConversationRecord) error {
		r.Inputs = append(r.Inputs, state.InputItem{ID: "i2", Type: state.InputTask, Payload: "second"}) //nolint:staticcheck // simulating an old replica's own write to the legacy field
		return nil
	}); err != nil {
		t.Fatalf("simulate straggling append: %v", err)
	}

	n, err := s.Sweep(context.Background())
	if err != nil {
		t.Fatalf("second sweep: %v", err)
	}
	if n != 1 {
		t.Fatalf("moved %d inputs on the second sweep, want 1 (i2)", n)
	}
	rec = claimRec(t, s.Conversations, "conv-1")
	if len(rec.Inputs) != 0 { //nolint:staticcheck // asserting the swept record's legacy field is empty
		t.Fatalf("the record still carries i2 after the second sweep: %+v", rec.Inputs) //nolint:staticcheck // same assertion
	}

	drainHeadInput(t, bus, "conv-1") // i1, queued by the first sweep
	got := queuedInputs(t, bus, "conv-1")
	if len(got) != 1 || got[0].ID != "i2" {
		t.Fatalf("i2 did not reach the queue: %+v", got)
	}
}

// TestLegacySweepNeverResubmitsAnAlreadyProcessedInput: an item named in
// the legacy ProcessedInputIDs list already ran and was already delivered
// — the sweep must never resubmit it (nothing would catch the duplicate
// run, since it never reaches the bus a first time through this path), and
// must leave it exactly where it is for pruneProcessed's own, unrelated
// cleanup.
func TestLegacySweepNeverResubmitsAnAlreadyProcessedInput(t *testing.T) {
	conv := legacyConv("conv-1",
		agentopsv1alpha1.InputItem{ID: "i1", Type: agentopsv1alpha1.InputTask, Payload: "already ran"},
		agentopsv1alpha1.InputItem{ID: "i2", Type: agentopsv1alpha1.InputTask, Payload: "still pending"},
	)
	conv.Status.ProcessedInputIDs = []string{"i1"} //nolint:staticcheck // the fixture deliberately seeds the legacy field this sweeper reads
	c := fakeClaimClient(t, conv).Build()
	bus := memory.Open()
	s := &LegacyInputSweeper{Conversations: claimStore(c), Bus: bus}

	n, err := s.Sweep(context.Background())
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if n != 1 {
		t.Fatalf("moved %d inputs, want 1 (only i2, never the already-processed i1)", n)
	}

	got := queuedInputs(t, bus, "conv-1")
	if len(got) != 1 || got[0].ID != "i2" {
		t.Fatalf("queue head = %+v, want only i2", got)
	}

	rec := claimRec(t, s.Conversations, "conv-1")
	if len(rec.Inputs) != 1 || rec.Inputs[0].ID != "i1" { //nolint:staticcheck // asserting the legacy record kept the processed item untouched
		t.Fatalf("i1 must be left on the record for pruneProcessed, got %+v", rec.Inputs) //nolint:staticcheck // same assertion
	}
	if len(rec.ProcessedInputIDs) != 1 || rec.ProcessedInputIDs[0] != "i1" { //nolint:staticcheck // asserting the legacy field is untouched
		t.Fatalf("ProcessedInputIDs must be left untouched, got %+v", rec.ProcessedInputIDs) //nolint:staticcheck // same assertion
	}
}

// errLegacySweepSubmitBoom is the deliberate failure failingSubmitBus
// reports, standing in for a bus outage.
var errLegacySweepSubmitBoom = errors.New("submit boom")

// failingSubmitBus is a commandbus.Bus whose Submit always fails, every
// other call forwarded to the real bus it wraps.
type failingSubmitBus struct {
	commandbus.Bus
}

func (failingSubmitBus) Submit(context.Context, commandbus.SubmitRequest) (commandbus.Task, error) {
	return commandbus.Task{}, errLegacySweepSubmitBoom
}

// TestLegacySweepLeavesTheRecordUntouchedOnASubmitFailure is task 4.1's own
// third case: a submit failure must skip the conversation for this tick
// rather than clear a record whose input never reached the queue — the
// retry on the NEXT tick resubmits the whole set, which the bus's own
// idempotency (design D9) makes safe.
func TestLegacySweepLeavesTheRecordUntouchedOnASubmitFailure(t *testing.T) {
	conv := legacyConv("conv-1", agentopsv1alpha1.InputItem{ID: "i1", Type: agentopsv1alpha1.InputTask, Payload: "first"})
	c := fakeClaimClient(t, conv).Build()
	s := &LegacyInputSweeper{Conversations: claimStore(c), Bus: failingSubmitBus{memory.Open()}}

	n, err := s.Sweep(context.Background())
	if err != nil {
		t.Fatalf("Sweep must log and skip, not fail the whole pass: %v", err)
	}
	if n != 0 {
		t.Fatalf("moved %d inputs, want 0", n)
	}

	rec := claimRec(t, s.Conversations, "conv-1")
	if len(rec.Inputs) != 1 || rec.Inputs[0].ID != "i1" { //nolint:staticcheck // asserting the legacy record is untouched after a failed submit
		t.Fatalf("the record must be left untouched for a retry, got %+v", rec.Inputs) //nolint:staticcheck // same assertion
	}
}

// TestLegacySweepSkipsAConversationWithNoLegacyInputs keeps the common
// steady-state case cheap: a record with nothing legacy is never read
// through Mutate at all.
func TestLegacySweepSkipsAConversationWithNoLegacyInputs(t *testing.T) {
	conv := claimTestConv("conv-1")
	c := fakeClaimClient(t, conv).Build()
	s := &LegacyInputSweeper{Conversations: claimStore(c), Bus: memory.Open()}

	n, err := s.Sweep(context.Background())
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if n != 0 {
		t.Fatalf("moved %d inputs, want 0", n)
	}
}

// TestLegacySweeperDefaultInterval pins the zero-means-default convention
// OrphanSweeper's own Interval field uses.
func TestLegacySweeperDefaultInterval(t *testing.T) {
	s := &LegacyInputSweeper{}
	if s.Interval != 0 {
		t.Fatalf("zero value must be the default sentinel, got %v", s.Interval)
	}
}

// TestLegacySweepPropagatesAListFailure: a transient read error listing
// conversations must stop the pass with an error, never be read as "nothing
// to sweep" — reusing orphansweep_test.go's own unreadableConversations
// fake, same pattern this package already uses for a store that is not
// ready yet.
func TestLegacySweepPropagatesAListFailure(t *testing.T) {
	c := fakeClaimClient(t, claimTestConv("conv-1")).Build()
	s := &LegacyInputSweeper{Conversations: unreadableConversations{claimStore(c)}, Bus: memory.Open()}

	if _, err := s.Sweep(context.Background()); !errors.Is(err, errOrphanSweepUnreadable) {
		t.Fatalf("Sweep = %v, want it wrapping the list failure", err)
	}
}

// errLegacySweepClearBoom is the deliberate failure updateFailingLegacyConversations
// reports from Update, standing in for a store outage that strikes AFTER
// the legacy inputs already reached the bus.
var errLegacySweepClearBoom = errors.New("clear boom")

// updateFailingLegacyConversations is a Conversations store whose Update
// always fails, every other call forwarded to the real store it wraps — so
// Get (which state.Mutate itself relies on to re-read before writing) still
// works, only the write back fails.
type updateFailingLegacyConversations struct {
	state.Collection[state.ConversationRecord]
}

func (updateFailingLegacyConversations) Update(context.Context, state.Key, state.Revision, state.ConversationRecord) (state.Revision, error) {
	return "", errLegacySweepClearBoom
}

// TestLegacySweepPropagatesAClearFailureButLeavesTheSubmitDone proves
// sweepOne's own error-wrap when clearing the legacy record fails after its
// submit already succeeded: the input has already reached the queue by
// then, so the failure must be reported (and the conversation left for the
// next tick, per Sweep's own log-and-skip contract — see
// TestLegacySweepLeavesTheRecordUntouchedOnASubmitFailure for the SUBMIT
// side of that same contract), never swallowed.
func TestLegacySweepPropagatesAClearFailureButLeavesTheSubmitDone(t *testing.T) {
	conv := legacyConv("conv-1", agentopsv1alpha1.InputItem{ID: "i1", Type: agentopsv1alpha1.InputTask, Payload: "first"})
	c := fakeClaimClient(t, conv).Build()
	bus := memory.Open()
	s := &LegacyInputSweeper{
		Conversations: updateFailingLegacyConversations{claimStore(c)},
		Bus:           bus,
	}

	if _, err := s.sweepOne(context.Background(), &state.ConversationRecord{
		Name:   "conv-1",
		Inputs: []state.InputItem{{ID: "i1", Type: state.InputTask, Payload: "first"}}, //nolint:staticcheck // the fixture deliberately seeds the legacy field this sweeper migrates
	}); !errors.Is(err, errLegacySweepClearBoom) {
		t.Fatalf("sweepOne = %v, want it wrapping the clear failure", err)
	}

	// The submit must have gone through before the clear ever ran.
	got := queuedInputs(t, bus, "conv-1")
	if len(got) != 1 || got[0].ID != "i1" {
		t.Fatalf("i1 never reached the queue despite the clear failure: %+v", got)
	}

	// Sweep itself must log-and-skip this conversation rather than fail the
	// whole pass, same contract the submit-failure case proves.
	n, err := s.Sweep(context.Background())
	if err != nil {
		t.Fatalf("Sweep must log and skip, not fail the whole pass: %v", err)
	}
	if n != 0 {
		t.Fatalf("moved %d inputs, want 0 (the only conversation's clear failed)", n)
	}
}

// TestLegacySweeperStartRunsOnATimerAndStopsWithItsContext is task 4.1's
// own Start test: the sweeper must actually run Sweep on its own ticker —
// never only when called directly — and must stop cleanly once ctx ends,
// the same Runnable contract OrphanSweeper's own Start honours.
func TestLegacySweeperStartRunsOnATimerAndStopsWithItsContext(t *testing.T) {
	conv := legacyConv("conv-1", agentopsv1alpha1.InputItem{ID: "i1", Type: agentopsv1alpha1.InputTask, Payload: "first"})
	c := fakeClaimClient(t, conv).Build()
	bus := memory.Open()
	s := &LegacyInputSweeper{Conversations: claimStore(c), Bus: bus, Interval: time.Millisecond}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Start(ctx) }()

	// Wait on the CONDITION the ticker is driving toward — the legacy input
	// reaching the queue — rather than a fixed sleep, with a deadline so a
	// stuck ticker fails the test instead of hanging it.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if got := queuedInputs(t, bus, "conv-1"); len(got) == 1 && got[0].ID == "i1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Start never moved the legacy input onto the queue")
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Start returned %v, want nil once its context ends", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not stop within 5s of its context ending")
	}
}
