//nolint:staticcheck // the migration's own test seeds the deprecated record fields on purpose
package controller

import (
	"context"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/kube"
)

// migrationFixture is a conversation record holding inputs an earlier release
// wrote there, the queue they move onto, and the sweep between them.
type migrationFixture struct {
	t      *testing.T
	store  state.Collection[state.ConversationRecord]
	blobs  state.Blobs
	queue  *inputqueue.Queue
	sweep  *InputMigrationSweeper
	client client.WithWatch
}

func newMigrationFixture(t *testing.T, name string) *migrationFixture {
	t.Helper()
	c := fakeClaimClient(t, claimTestConv(name)).Build()
	store := claimStore(c)
	queue := &inputqueue.Queue{Bus: memory.Open(), Conversations: store}
	blobs := kube.OpenBlobs(c, claimTestNS)
	return &migrationFixture{
		t: t, store: store, blobs: blobs, queue: queue, client: c,
		sweep: &InputMigrationSweeper{Conversations: store, Inputs: queue, Blobs: blobs},
	}
}

// legacy appends inputs to the record's own list, as a replica of the earlier
// release still does while a rollout is under way.
func (f *migrationFixture) legacy(name string, items ...state.InputItem) {
	f.t.Helper()
	_, err := state.Mutate(context.Background(), f.store, state.Key(name), func(rec *state.ConversationRecord) error {
		rec.Inputs = append(rec.Inputs, items...)
		return nil
	})
	if err != nil {
		f.t.Fatalf("append legacy inputs: %v", err)
	}
}

func (f *migrationFixture) waitingIDs(name string) []string {
	f.t.Helper()
	waiting, err := f.queue.Waiting(context.Background(), name)
	if err != nil {
		f.t.Fatal(err)
	}
	ids := make([]string, 0, len(waiting))
	for i := range waiting {
		ids = append(ids, waiting[i].Item.ID)
	}
	return ids
}

func (f *migrationFixture) sweepOnce() int {
	f.t.Helper()
	n, err := f.sweep.Sweep(context.Background())
	if err != nil {
		f.t.Fatalf("sweep: %v", err)
	}
	return n
}

func legacyInput(id string) state.InputItem {
	return state.InputItem{ID: id, Type: state.InputTask, Payload: "text " + id, ReceivedAt: time.Now()}
}

func equalIDs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Two legacy inputs move once each, a second pass changes nothing, and an input
// appended after the first pass is moved by the next.
func TestTheSweepMovesEachLegacyInputOnceAndCatchesALaterOne(t *testing.T) {
	f := newMigrationFixture(t, "conv-1")
	f.legacy("conv-1", legacyInput("in-1"), legacyInput("in-2"))

	if n := f.sweepOnce(); n != 2 {
		t.Fatalf("the first sweep must move both inputs, moved %d", n)
	}
	if got := f.waitingIDs("conv-1"); !equalIDs(got, []string{"in-1", "in-2"}) {
		t.Fatalf("both inputs must wait on the queue in order, got %v", got)
	}
	if rec := claimRec(t, f.store, "conv-1"); len(rec.Inputs) != 0 {
		t.Fatalf("the record must be cleared of what moved, got %+v", rec.Inputs)
	}

	if n := f.sweepOnce(); n != 0 {
		t.Fatalf("a second sweep has nothing to move, moved %d", n)
	}
	if got := f.waitingIDs("conv-1"); len(got) != 2 {
		t.Fatalf("a second sweep must not queue anything twice, got %v", got)
	}

	f.legacy("conv-1", legacyInput("in-3")) // an old replica, still appending
	if n := f.sweepOnce(); n != 1 {
		t.Fatalf("the next sweep must move the input appended since, moved %d", n)
	}
	if got := f.waitingIDs("conv-1"); !equalIDs(got, []string{"in-1", "in-2", "in-3"}) {
		t.Fatalf("the late input must join the queue, got %v", got)
	}
}

// A sweep that died between the submit and the clear leaves the input on both:
// the next one queues nothing again, because the input id is the command id.
func TestTheSweepIsIdempotentByInputIDAfterACrashBeforeTheClear(t *testing.T) {
	f := newMigrationFixture(t, "conv-1")
	f.legacy("conv-1", legacyInput("in-1"), legacyInput("in-2"))
	if err := f.queue.Submit(context.Background(), "conv-1", "in-1", legacyInput("in-1"), nil); err != nil {
		t.Fatal(err)
	}

	f.sweepOnce()

	if got := f.waitingIDs("conv-1"); !equalIDs(got, []string{"in-1", "in-2"}) {
		t.Fatalf("the input already queued must stay one, got %v", got)
	}
	if rec := claimRec(t, f.store, "conv-1"); len(rec.Inputs) != 0 {
		t.Fatalf("the record must end cleared, got %+v", rec.Inputs)
	}
}

// What an earlier release already ran is never queued again: a processed input
// is dropped with its payload, and one named by a run still reporting waits for
// that report.
func TestTheSweepNeverQueuesWhatALegacyRunConsumed(t *testing.T) {
	ctx := context.Background()
	f := newMigrationFixture(t, "conv-1")
	processed := legacyInput("done-1")
	processed.PayloadRef = "blob-done"
	if err := f.blobs.Put(ctx, "blob-done", state.Blob{ConversationName: "conv-1", Type: state.InputTask, Payload: "old text"}); err != nil {
		t.Fatal(err)
	}
	f.legacy("conv-1", processed, legacyInput("running-1"), legacyInput("fresh-1"))
	if _, err := state.Mutate(ctx, f.store, "conv-1", func(rec *state.ConversationRecord) error {
		rec.ProcessedInputIDs = []string{"done-1"}
		rec.Inflight = &state.InflightRun{RunID: "run-1", InputIDs: []string{"running-1"}, DispatchedAt: time.Now()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if n := f.sweepOnce(); n != 1 {
		t.Fatalf("only the pending input moves, moved %d", n)
	}
	if got := f.waitingIDs("conv-1"); !equalIDs(got, []string{"fresh-1"}) {
		t.Fatalf("only the input no run consumed may be queued, got %v", got)
	}
	if _, err := f.blobs.Get(ctx, "blob-done"); err == nil {
		t.Fatal("the payload of an input already run must be released")
	}
	rec := claimRec(t, f.store, "conv-1")
	if len(rec.Inputs) != 1 || rec.Inputs[0].ID != "running-1" {
		t.Fatalf("the input of the run still reporting stays on the record until it does, got %+v", rec.Inputs)
	}
}

// A conversation on its way out is left to its finalizer, which releases the
// payloads a legacy input holds.
func TestTheSweepLeavesAConversationBeingDeleted(t *testing.T) {
	f := newMigrationFixture(t, "conv-1")
	f.legacy("conv-1", legacyInput("in-1"))
	rec := claimRec(t, f.store, "conv-1")
	now := time.Now()
	rec.DeletionRequestedAt = &now

	if n, err := f.sweep.sweepConversation(context.Background(), rec); err != nil || n != 0 {
		t.Fatalf("a deleting conversation is not swept: %d, %v", n, err)
	}
	if got := f.waitingIDs("conv-1"); len(got) != 0 {
		t.Fatalf("nothing may be queued for it, got %v", got)
	}
}

// The sweep is a leader-only Runnable on a timer.
func TestTheSweepRunsOnATimer(t *testing.T) {
	f := newMigrationFixture(t, "conv-1")
	f.sweep.Interval = 20 * time.Millisecond
	f.sweep.Commands = command.NewProcessor(nil)
	f.sweep.RegisterCommands()
	f.legacy("conv-1", legacyInput("in-1"))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.sweep.Start(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("the sweep must end cleanly: %v", err)
		}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(f.waitingIDs("conv-1")) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := f.waitingIDs("conv-1"); !equalIDs(got, []string{"in-1"}) {
		t.Fatalf("the timer must move the legacy input, got %v", got)
	}
	f.legacy("conv-1", legacyInput("in-2"))
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(f.waitingIDs("conv-1")) < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	if got := f.waitingIDs("conv-1"); !equalIDs(got, []string{"in-1", "in-2"}) {
		t.Fatalf("the timer must catch an input appended later, got %v", got)
	}
}
