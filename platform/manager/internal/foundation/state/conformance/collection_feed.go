package conformance

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

func testFeedEventShape[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	events, err := s.Watch(ctx, "")
	if err != nil {
		t.Fatalf(fmtWatch, err)
	}

	key := fx.Key("feed-shape")
	_, rev, err := s.Create(ctx, key, fx.Edit(fx.New(), 1))
	if err != nil {
		t.Fatalf(fmtCreate, err)
	}

	evt := mustRecvEventMatching(t, events, 5*time.Second, func(e state.Event[T]) bool {
		return e.Type == state.EventPut && e.Key == key && e.Revision == rev
	})
	if fx.Marker(evt.Record) != 1 {
		t.Fatalf("event marker = %d, want 1", fx.Marker(evt.Record))
	}
}

func testFeedResumeContinuity[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	formerLeaderEvents, err := s.Watch(ctx, "")
	if err != nil {
		t.Fatalf(fmtWatch, err)
	}
	key := fx.Key("resume-leader")
	if _, _, err = s.Create(ctx, key, fx.New()); err != nil {
		t.Fatalf(fmtCreate, err)
	}
	createEvt := mustRecvEvent(t, formerLeaderEvents, 5*time.Second)
	resumePoint := createEvt.Resume

	// The former leader is gone: nothing more is read from
	// formerLeaderEvents, while a change still lands.
	cur, rev, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf(fmtGet, err)
	}
	if _, err = s.Update(ctx, key, rev, fx.Edit(cur, 1)); err != nil {
		t.Fatalf(fmtUpdate, err)
	}

	resumed, err := s.Watch(ctx, resumePoint)
	if err != nil {
		t.Fatalf("Watch(resume): %v", err)
	}
	mustRecvEventMatching(t, resumed, 5*time.Second, func(e state.Event[T]) bool {
		return e.Key == key && e.Type == state.EventPut && fx.Marker(e.Record) == 1
	})
}

func testFeedNoGapAcrossDisconnect[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) { //nolint:cyclop,gocognit // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	events, err := s.Watch(ctx, "")
	if err != nil {
		t.Fatalf(fmtWatch, err)
	}
	key := fx.Key("no-gap")
	if _, _, err = s.Create(ctx, key, fx.Edit(fx.New(), 0)); err != nil {
		t.Fatalf(fmtCreate, err)
	}
	firstEvt := mustRecvEvent(t, events, 5*time.Second)
	lastSeen := firstEvt.Resume

	const duringDisconnect = 20
	cur, currentRev, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf(fmtGet, err)
	}
	for i := 1; i <= duringDisconnect; i++ {
		currentRev, err = s.Update(ctx, key, currentRev, fx.Edit(cur, i))
		if err != nil {
			t.Fatalf("Update %d: %v", i, err)
		}
	}

	resumed, err := s.Watch(ctx, lastSeen)
	if err != nil {
		t.Fatalf("Watch(resume): %v", err)
	}
	drained := drainQuiet(resumed, 500*time.Millisecond)
	markers := make([]int, 0, len(drained))
	for _, evt := range drained {
		markers = append(markers, fx.Marker(evt.Record))
	}

	var collapsed []int
	for _, m := range markers {
		if len(collapsed) == 0 || collapsed[len(collapsed)-1] != m {
			collapsed = append(collapsed, m)
		}
	}
	for len(collapsed) > 0 && collapsed[0] == 0 {
		collapsed = collapsed[1:]
	}
	if len(collapsed) != duringDisconnect {
		t.Fatalf("got markers %v after collapsing duplicates, want exactly %d entries (1..%d) — gap or reorder across the disconnect", collapsed, duringDisconnect, duringDisconnect)
	}
	for i, m := range collapsed {
		if want := i + 1; m != want {
			t.Fatalf("event %d marker = %d, want %d — gap or reorder across the disconnect", i, m, want)
		}
	}
}

func testFeedStaleSnapshotCaughtByCAS[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	events, err := s.Watch(ctx, "")
	if err != nil {
		t.Fatalf(fmtWatch, err)
	}
	key := fx.Key("stale-snapshot")
	if _, _, err = s.Create(ctx, key, fx.Edit(fx.New(), 1)); err != nil {
		t.Fatalf(fmtCreate, err)
	}
	snapshot := mustRecvEvent(t, events, 5*time.Second)

	current, currentRev, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf("Get (second actor): %v", err)
	}
	if _, err := s.Update(ctx, key, currentRev, fx.Edit(current, 2)); err != nil {
		t.Fatalf("Update (second actor): %v", err)
	}

	if _, err := s.Update(ctx, key, snapshot.Revision, fx.Edit(snapshot.Record, 3)); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("stale consumer Update error = %v, want ErrConflict", err)
	}

	mustRecvEventMatching(t, events, 5*time.Second, func(e state.Event[T]) bool {
		return e.Key == key && fx.Marker(e.Record) == 2
	})
}

// --- Requirement: Deletion is requested, then completed by releasing finalizers ---
