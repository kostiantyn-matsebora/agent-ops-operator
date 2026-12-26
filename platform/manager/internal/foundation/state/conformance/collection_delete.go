package conformance

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

func testDeleteWithoutFinalizer[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	events, err := s.Watch(ctx, "")
	if err != nil {
		t.Fatalf(fmtWatch, err)
	}
	key := fx.Key("delete-plain")
	if _, _, err := s.Create(ctx, key, fx.New()); err != nil {
		t.Fatalf(fmtCreate, err)
	}

	if err := s.Delete(ctx, key); err != nil {
		t.Fatalf(fmtDelete, err)
	}
	if _, _, err := s.Get(ctx, key); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("Get after Delete error = %v, want ErrNotFound", err)
	}
	mustRecvEventMatching(t, events, 5*time.Second, func(e state.Event[T]) bool {
		return e.Type == state.EventDelete && e.Key == key
	})
	if err := s.Delete(ctx, key); err != nil {
		t.Fatalf("Delete of an absent key: %v", err)
	}
}

func testDeleteHeldRecordMarked[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) { //nolint:cyclop // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	events, err := s.Watch(ctx, "")
	if err != nil {
		t.Fatalf(fmtWatch, err)
	}
	key := fx.Key("delete-held")
	if _, _, err = s.Create(ctx, key, fx.Hold.Hold(fx.New())); err != nil {
		t.Fatalf(fmtCreate, err)
	}

	if err = s.Delete(ctx, key); err != nil {
		t.Fatalf(fmtDelete, err)
	}
	got, _, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf("Get of a held record after Delete: %v", err)
	}
	if !fx.Hold.Marked(got) {
		t.Fatalf("a held record after Delete is not marked")
	}
	mustRecvEventMatching(t, events, 5*time.Second, func(e state.Event[T]) bool {
		return e.Type == state.EventPut && e.Key == key && fx.Hold.Marked(e.Record)
	})

	time.Sleep(1100 * time.Millisecond) // past whole-second timestamp precision
	if err = s.Delete(ctx, key); err != nil {
		t.Fatalf("second Delete: %v", err)
	}
	again, _, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf(fmtGet, err)
	}
	if !fx.Hold.Marked(again) {
		t.Fatalf("second Delete unmarked a held record")
	}
}

func testReleaseLastFinalizerRemoves[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) { //nolint:cyclop // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	events, err := s.Watch(ctx, "")
	if err != nil {
		t.Fatalf(fmtWatch, err)
	}
	key := fx.Key("release")
	held := fx.Hold.AddSecond(fx.Hold.Hold(fx.New()))
	if _, _, err = s.Create(ctx, key, held); err != nil {
		t.Fatalf(fmtCreate, err)
	}
	if err = s.Delete(ctx, key); err != nil {
		t.Fatalf(fmtDelete, err)
	}

	rec, rev, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf(fmtGet, err)
	}
	// fx.Hold.Hold sets the finalizer set to exactly one, modelling "one of
	// two released".
	rev, err = s.Update(ctx, key, rev, fx.Hold.Hold(rec))
	if err != nil {
		t.Fatalf("Update releasing one finalizer: %v", err)
	}
	rec, _, err = s.Get(ctx, key)
	if err != nil || fx.Hold.NumFinalizers(rec) != 1 || !fx.Hold.Marked(rec) {
		t.Fatalf("after releasing one of two: %+v, %v — want the record, marked, one finalizer", rec, err)
	}

	if _, err := s.Update(ctx, key, rev, fx.Hold.Release(rec)); err != nil {
		t.Fatalf("Update releasing the last finalizer: %v", err)
	}
	if _, _, err := s.Get(ctx, key); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("Get after the last release error = %v, want ErrNotFound", err)
	}
	mustRecvEventMatching(t, events, 5*time.Second, func(e state.Event[T]) bool {
		return e.Type == state.EventDelete && e.Key == key
	})
}

func testFinalizerAddRefusedWhenDeleting[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	t.Helper()
	ctx := context.Background()
	key := fx.Key("no-new-hold")
	if _, _, err := s.Create(ctx, key, fx.Hold.Hold(fx.New())); err != nil {
		t.Fatalf(fmtCreate, err)
	}
	if err := s.Delete(ctx, key); err != nil {
		t.Fatalf(fmtDelete, err)
	}
	rec, rev, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf(fmtGet, err)
	}
	if _, err = s.Update(ctx, key, rev, fx.Hold.AddSecond(rec)); !errors.Is(err, state.ErrDeleting) {
		t.Fatalf("Update adding a finalizer error = %v, want ErrDeleting", err)
	}
	got, _, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf(fmtGet, err)
	}
	if fx.Hold.NumFinalizers(got) != 1 {
		t.Fatalf("refused Update changed the finalizer set: %+v", got)
	}
}

func testCreateRefusedWhileDeleting[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	t.Helper()
	ctx := context.Background()
	key := fx.Key("still-held")
	if _, _, err := s.Create(ctx, key, fx.Hold.Hold(fx.New())); err != nil {
		t.Fatalf(fmtCreate, err)
	}
	if err := s.Delete(ctx, key); err != nil {
		t.Fatalf(fmtDelete, err)
	}
	if _, _, err := s.Create(ctx, key, fx.New()); !errors.Is(err, state.ErrAlreadyExists) {
		t.Fatalf("Create over a marked record error = %v, want ErrAlreadyExists", err)
	}
}

// --- The conditional delete added by state-store-generic-contract (D-10) ---

func testDeleteAtStaleRevision[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	t.Helper()
	ctx := context.Background()
	key := fx.Key("deleteat-stale")
	_, stale, err := s.Create(ctx, key, fx.Edit(fx.New(), 1))
	if err != nil {
		t.Fatal(err)
	}
	rewritten := fx.Edit(fx.New(), 2)
	if _, err = s.Update(ctx, key, stale, rewritten); err != nil {
		t.Fatal(err)
	}

	if err = s.DeleteAt(ctx, key, stale); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("DeleteAt on a stale revision = %v, want ErrConflict", err)
	}
	got, _, err := s.Get(ctx, key)
	if err != nil || fx.Marker(got) != 2 {
		t.Fatalf("the record after a refused DeleteAt = %+v, %v; want it intact", got, err)
	}
}

func testDeleteAtCurrentRevision[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	t.Helper()
	ctx := context.Background()
	key := fx.Key("deleteat-current")
	if _, _, err := s.Create(ctx, key, fx.New()); err != nil {
		t.Fatal(err)
	}
	_, rev, err := s.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAt(ctx, key, rev); err != nil {
		t.Fatalf("DeleteAt on the current revision: %v", err)
	}
	if _, _, err := s.Get(ctx, key); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("Get after DeleteAt = %v, want ErrNotFound", err)
	}
}

func testDeleteAtAbsentKey[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	t.Helper()
	key := fx.Key("deleteat-absent")
	if err := s.DeleteAt(context.Background(), key, "1"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("DeleteAt of an absent key = %v, want ErrNotFound", err)
	}
}

func testDeleteAtHeldRecordMarked[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	t.Helper()
	ctx := context.Background()
	key := fx.Key("deleteat-finalizer")
	if _, _, err := s.Create(ctx, key, fx.Hold.Hold(fx.New())); err != nil {
		t.Fatal(err)
	}
	_, rev, _ := s.Get(ctx, key)
	if err := s.DeleteAt(ctx, key, rev); err != nil {
		t.Fatalf("DeleteAt: %v", err)
	}
	marked, _, err := s.Get(ctx, key)
	if err != nil || !fx.Hold.Marked(marked) {
		t.Fatalf("a held record after DeleteAt = %+v, %v; want it readable and marked", marked, err)
	}
}

// --- Requirement: A record carries a backend-minted identity ---
