package handler

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// releaseFake is a signals collection with hooks, enough to script a source
// recreated between the listing and the delete.
type releaseFake struct {
	state.Collection[store.SignalRecord]
	recs       map[state.Key]store.SignalRecord
	afterList  func()
	deleteErrs []error // consumed one per DeleteAt call
	deletes    int
	revs       map[state.Key]int // revision per key, absent = 1
	atDelete   func()            // runs before each DeleteAt, to rewrite a record mid-decision
	live       string            // identity of the source holding "src"; empty = none
}

func (f *releaseFake) rewrite(k state.Key, r store.SignalRecord) {
	f.recs[k] = r
	if f.revs == nil {
		f.revs = map[state.Key]int{}
	}
	f.revs[k] = f.rev(k) + 1
}

func (f *releaseFake) rev(k state.Key) int {
	if n, ok := f.revs[k]; ok {
		return n
	}
	return 1
}

func (f *releaseFake) List(_ context.Context, idx state.Index[store.SignalRecord], v string) ([]store.SignalRecord, error) {
	var out []store.SignalRecord
	for _, r := range f.recs {
		r := r
		if got, ok := idx.Value(&r); ok && got == v {
			out = append(out, r)
		}
	}
	if f.afterList != nil {
		f.afterList()
	}
	return out, nil
}

func (f *releaseFake) Get(_ context.Context, k state.Key) (store.SignalRecord, state.Revision, error) {
	r, ok := f.recs[k]
	if !ok {
		return r, "", state.ErrNotFound
	}
	return r, state.Revision(strconv.Itoa(f.rev(k))), nil
}

func (f *releaseFake) DeleteAt(_ context.Context, k state.Key, rev state.Revision) error {
	if f.atDelete != nil {
		hook := f.atDelete
		f.atDelete = nil
		hook()
	}
	if _, ok := f.recs[k]; !ok {
		return state.ErrNotFound
	}
	if string(rev) != strconv.Itoa(f.rev(k)) {
		return state.ErrConflict
	}
	f.deletes++
	if len(f.deleteErrs) > 0 {
		err := f.deleteErrs[0]
		f.deleteErrs = f.deleteErrs[1:]
		if err != nil {
			return err
		}
	}
	delete(f.recs, k)
	return nil
}

type windowFake struct {
	state.Collection[store.CooldownWindow]
	win map[state.Key]store.CooldownWindow
}

func (w *windowFake) Get(_ context.Context, k state.Key) (store.CooldownWindow, state.Revision, error) {
	r, ok := w.win[k]
	if !ok {
		return r, "", state.ErrNotFound
	}
	return r, "1", nil
}

func (w *windowFake) Delete(_ context.Context, k state.Key) error {
	delete(w.win, k)
	return nil
}

func (w *windowFake) Update(_ context.Context, k state.Key, _ state.Revision, r store.CooldownWindow) (state.Revision, error) {
	w.win[k] = r
	return "2", nil
}

func newRelease(sigs ...store.SignalRecord) (*SourceReleaser, *releaseFake, *windowFake) {
	f := &releaseFake{recs: map[state.Key]store.SignalRecord{}}
	for _, s := range sigs {
		f.recs[state.Key(s.Name)] = s
	}
	w := &windowFake{win: map[state.Key]store.CooldownWindow{
		"src":   {Entries: []store.CooldownEntry{{InitiationID: "x"}}},
		"other": {Entries: []store.CooldownEntry{{InitiationID: "y"}}},
	}}
	r := &SourceReleaser{Signals: f, Cooldowns: w, Backoff: time.Millisecond,
		Live: func(context.Context, string) (string, bool, error) { return f.live, f.live != "", nil }}
	return r, f, w
}

func sig(name, source, id string) store.SignalRecord {
	return store.SignalRecord{Name: name, SourceRef: source, SourceID: id}
}

func TestReleaseRemovesOneSourceAndNoOtherTwice(t *testing.T) {
	r, f, w := newRelease(sig("a", "src", "1"), sig("b", "src", ""), sig("c", "other", "2"))
	for i := 0; i < 2; i++ {
		if err := r.Release(context.Background(), "src"); err != nil {
			t.Fatalf("release %d: %v", i, err)
		}
	}
	if len(f.recs) != 1 || f.recs["c"].Name != "c" {
		t.Fatalf("signals left = %v, want only the other source's", f.recs)
	}
	if _, kept := w.win["src"]; kept || len(w.win["other"].Entries) != 1 {
		t.Fatalf("windows = %v, want src removed and other untouched", w.win)
	}
}

func TestReleaseOfASourceWithNoSignalsIsNotAnError(t *testing.T) {
	r, _, _ := newRelease()
	if err := r.Release(context.Background(), "gone"); err != nil {
		t.Fatalf("release: %v, want nil", err)
	}
}

func TestReleaseKeepsASuccessorsSignalsAndWindow(t *testing.T) {
	r, f, w := newRelease(sig("old", "src", "1"), sig("new", "src", "2"))
	f.live = "2"
	if err := r.Release(context.Background(), "src"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, ok := f.recs["old"]; ok {
		t.Fatal("the departed incarnation's signal survived")
	}
	if _, ok := f.recs["new"]; !ok {
		t.Fatal("the successor's signal was deleted")
	}
	if len(w.win["src"].Entries) != 1 {
		t.Fatalf("successor's window cleared: %v", w.win["src"])
	}
}

func TestReleaseSparesASourceRecreatedMidRelease(t *testing.T) {
	r, f, w := newRelease(sig("old", "src", "1"), sig("new", "src", "2"))
	// the name is free when the signals are listed; a successor appears before
	// the first delete is decided
	f.afterList = func() { f.live = "2" }
	if err := r.Release(context.Background(), "src"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, ok := f.recs["new"]; !ok {
		t.Fatal("a source recreated mid-release lost its signal")
	}
	if _, ok := f.recs["old"]; ok {
		t.Fatal("the departed incarnation's signal survived")
	}
	if len(w.win["src"].Entries) != 1 {
		t.Fatalf("recreated source's window cleared: %v", w.win["src"])
	}
}

func TestReleaseRetriesAConflictAndDecidesAgain(t *testing.T) {
	r, f, _ := newRelease(sig("a", "src", "1"))
	f.deleteErrs = []error{state.ErrConflict, state.ErrConflict, nil}
	if err := r.Release(context.Background(), "src"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if f.deletes != 3 || len(f.recs) != 0 {
		t.Fatalf("deletes = %d, left = %d, want 3 and none", f.deletes, len(f.recs))
	}
}

func TestReleaseGivesUpAfterBoundedConflicts(t *testing.T) {
	r, f, _ := newRelease(sig("a", "src", "1"))
	f.deleteErrs = []error{state.ErrConflict, state.ErrConflict, state.ErrConflict,
		state.ErrConflict, state.ErrConflict, state.ErrConflict}
	err := r.Release(context.Background(), "src")
	if !errors.Is(err, state.ErrConflict) || f.deletes != releaseMaxAttempts {
		t.Fatalf("err = %v after %d deletes, want ErrConflict after %d", err, f.deletes, releaseMaxAttempts)
	}
}

func TestReleaseDoesNotDeleteASignalRewrittenAfterTheDecision(t *testing.T) {
	r, f, _ := newRelease(sig("a", "src", "1"))
	// the name is free at the first decision, then the signal is rewritten
	// under a successor before the delete lands
	f.atDelete = func() {
		f.live = "2"
		f.rewrite("a", sig("a", "src", "2"))
	}
	if err := r.Release(context.Background(), "src"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, ok := f.recs["a"]; !ok {
		t.Fatal("a signal rewritten after the decision was deleted on the stale revision")
	}
	if f.deletes != 0 {
		t.Fatalf("deletes = %d, want 0 once the re-decision spares it", f.deletes)
	}
}

func TestReleaseTreatsASignalGoneAtDeleteAsDone(t *testing.T) {
	r, f, _ := newRelease(sig("a", "src", "1"))
	f.atDelete = func() { delete(f.recs, "a") }
	if err := r.Release(context.Background(), "src"); err != nil {
		t.Fatalf("release: %v, want nil", err)
	}
}

// receiptFake is the counters collection of a releaser: it records what was
// asked to be removed, and holds one source's counters per key.
type receiptFake struct {
	state.Collection[store.Received]
	rec map[state.Key]store.Received
}

func (f *receiptFake) Delete(_ context.Context, k state.Key) error {
	delete(f.rec, k)
	return nil
}

func TestReleaseRemovesTheCountersOfASourceNothingHolds(t *testing.T) {
	r, rel, _ := newRelease()
	f := &receiptFake{rec: map[state.Key]store.Received{"src": {Total: 7}, "other": {Total: 3}}}
	r.Receipts = f

	rel.live = "successor" // a source holds the name: its counters stay
	if err := r.Release(context.Background(), "src"); err != nil {
		t.Fatalf("release while held: %v", err)
	}
	if _, ok := f.rec["src"]; !ok {
		t.Fatal("the counters of a source still held were removed")
	}

	rel.live = "" // nothing holds it
	if err := r.Release(context.Background(), "src"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, ok := f.rec["src"]; ok {
		t.Fatal("the counters of a deleted source remain")
	}
	if f.rec["other"].Total != 3 {
		t.Fatal("another source's counters changed")
	}
}

type failingDelete struct {
	state.Collection[store.CooldownWindow]
}

func (failingDelete) Delete(context.Context, state.Key) error { return errors.New("boom") }

func TestReleaseReportsAFailedRemovalOfTheWindow(t *testing.T) {
	r, _, _ := newRelease()
	r.Cooldowns = failingDelete{}
	if err := r.Release(context.Background(), "src"); err == nil || !strings.Contains(err.Error(), "cooldown window") {
		t.Fatalf("Release = %v, want the window removal failure", err)
	}
}

type failingReceipts struct {
	state.Collection[store.Received]
}

func (failingReceipts) Delete(context.Context, state.Key) error { return errors.New("boom") }

func TestReleaseReportsAFailedRemovalOfTheCounters(t *testing.T) {
	r, _, _ := newRelease()
	r.Receipts = failingReceipts{}
	if err := r.Release(context.Background(), "src"); err == nil || !strings.Contains(err.Error(), "receipt counters") {
		t.Fatalf("Release = %v, want the counters removal failure", err)
	}
}
