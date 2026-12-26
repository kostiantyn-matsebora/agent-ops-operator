package conformance

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// Run executes every state.Collection[T] scenario against a collection open
// constructs fresh for each leaf, driven by decl (so it exercises exactly
// the indexes decl declares) and fx (so it never names a field of T). One
// t.Run per scenario, named for the capability it proves.
func Run[T any](t *testing.T, open func() state.Collection[T], decl state.Decl[T], fx Fixture[T]) {
	t.Helper()

	t.Run("WritesAreCAS", func(t *testing.T) {
		t.Run("TwoActorsRaceExactlyOneWinsNoMerge", func(t *testing.T) { testCASTwoActorsRace(t, open(), fx) })
		t.Run("StaleClaimNeverMergedChangesNothing", func(t *testing.T) { testCASStaleClaimNeverMerged(t, open(), fx) })
		t.Run("CreateRefusedWhenKeyAlreadyExists", func(t *testing.T) { testCreateRefusedOnExistingKey(t, open(), fx) })
	})

	t.Run("CreateReturnsTheStoredRecord", func(t *testing.T) {
		t.Run("ReturnedRecordMatchesASubsequentGet", func(t *testing.T) { testCreateReturnsStoredRecord(t, open(), fx) })
	})

	t.Run("LookupByKeyOrDeclaredIndex", func(t *testing.T) {
		t.Run("EveryDeclaredIndexReturnsExactlyMatchingSet", func(t *testing.T) { testEveryDeclaredIndex(t, open(), decl, fx) })
		t.Run("QueryOutsideIndexSetRefused", func(t *testing.T) { testUnknownIndexRefused(t, open(), fx) })
	})

	t.Run("ChangeFeedIsAtLeastOnceAndResumable", func(t *testing.T) {
		t.Run("EventsCarryKeyRevisionRecord", func(t *testing.T) { testFeedEventShape(t, open(), fx) })
		t.Run("NewLeaderResumesFromStateAlone", func(t *testing.T) { testFeedResumeContinuity(t, open(), fx) })
		t.Run("NoGapAcrossConsumerDisconnect", func(t *testing.T) { testFeedNoGapAcrossDisconnect(t, open(), fx) })
		t.Run("StaleSnapshotCaughtByWriteNotRead", func(t *testing.T) { testFeedStaleSnapshotCaughtByCAS(t, open(), fx) })
	})

	t.Run("DeletionIsRequestedThenCompletedByReleasingFinalizers", func(t *testing.T) {
		t.Run("RecordWithoutFinalizerRemovedAtOnce", func(t *testing.T) { testDeleteWithoutFinalizer(t, open(), fx) })
		if fx.Hold != nil {
			t.Run("HeldRecordStaysVisibleWithMarker", func(t *testing.T) { testDeleteHeldRecordMarked(t, open(), fx) })
			t.Run("ReleasingLastFinalizerRemovesRecord", func(t *testing.T) { testReleaseLastFinalizerRemoves(t, open(), fx) })
			t.Run("FinalizerCannotBeAddedToMarkedRecord", func(t *testing.T) { testFinalizerAddRefusedWhenDeleting(t, open(), fx) })
			t.Run("CreateRefusedWhileMarkedRecordRemains", func(t *testing.T) { testCreateRefusedWhileDeleting(t, open(), fx) })
		}
	})

	t.Run("DeleteAtIsConditionalOnTheCallersRevision", func(t *testing.T) {
		t.Run("StaleRevisionRefusedAndRecordIntact", func(t *testing.T) { testDeleteAtStaleRevision(t, open(), fx) })
		t.Run("CurrentRevisionRemovesTheRecord", func(t *testing.T) { testDeleteAtCurrentRevision(t, open(), fx) })
		t.Run("AbsentKeyIsNotFound", func(t *testing.T) { testDeleteAtAbsentKey(t, open(), fx) })
		if fx.Hold != nil {
			t.Run("HeldRecordIsMarkedNotRemoved", func(t *testing.T) { testDeleteAtHeldRecordMarked(t, open(), fx) })
		}
	})

	if fx.Identity != nil {
		t.Run("RecordCarriesBackendMintedIdentity", func(t *testing.T) {
			t.Run("IdentityStableAcrossUpdatesAndNewAfterRecreate", func(t *testing.T) { testIdentityStableAndRenewed(t, open(), fx) })
			t.Run("CallerSuppliedIdentityIgnored", func(t *testing.T) { testIdentityCallerSuppliedIgnored(t, open(), fx) })
		})
	}

	t.Run("ScopeIsFixedAtConstruction", func(t *testing.T) {
		t.Run("TwoInstallsNeverSeeEachOther", func(t *testing.T) { testScopeIsolation(t, open, open, decl, fx) })
	})
}

// --- Requirement: Writes are compare-and-swap on an opaque revision ---

func testCASTwoActorsRace[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	ctx := context.Background()
	key := fx.Key("cas-race")
	_, rev, err := s.Create(ctx, key, fx.New())
	if err != nil {
		t.Fatalf(fmtCreate, err)
	}

	var wg sync.WaitGroup
	results := make(chan error, 2)
	write := func(marker int) {
		defer wg.Done()
		_, err := s.Update(ctx, key, rev, fx.Edit(fx.New(), marker))
		results <- err
	}
	wg.Add(2)
	go write(1)
	go write(2)
	wg.Wait()
	close(results)

	var oks, conflicts int
	for err := range results {
		switch {
		case err == nil:
			oks++
		case errors.Is(err, state.ErrConflict):
			conflicts++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if oks != 1 || conflicts != 1 {
		t.Fatalf("got %d successes and %d conflicts, want exactly one of each", oks, conflicts)
	}

	final, _, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf(fmtGet, err)
	}
	if m := fx.Marker(final); m != 1 && m != 2 {
		t.Fatalf("final marker = %d, want exactly one actor's write, never a merge", m)
	}
}

func testCASStaleClaimNeverMerged[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	ctx := context.Background()
	key := fx.Key("cas-stale")
	_, staleRev, err := s.Create(ctx, key, fx.New())
	if err != nil {
		t.Fatalf(fmtCreate, err)
	}

	if _, err := s.Update(ctx, key, staleRev, fx.Edit(fx.New(), 1)); err != nil {
		t.Fatalf("Update (winning write): %v", err)
	}

	if _, err := s.Update(ctx, key, staleRev, fx.Edit(fx.New(), 2)); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("stale Update error = %v, want ErrConflict", err)
	}

	got, _, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf(fmtGet, err)
	}
	if fx.Marker(got) != 1 {
		t.Fatalf("marker = %d after a refused stale write, want 1 unchanged", fx.Marker(got))
	}
}

func testCreateRefusedOnExistingKey[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	ctx := context.Background()
	key := fx.Key("create-twice")
	if _, _, err := s.Create(ctx, key, fx.Edit(fx.New(), 1)); err != nil {
		t.Fatalf("first Create: %v", err)
	}

	if _, _, err := s.Create(ctx, key, fx.Edit(fx.New(), 2)); !errors.Is(err, state.ErrAlreadyExists) {
		t.Fatalf("second Create error = %v, want ErrAlreadyExists", err)
	} else if errors.Is(err, state.ErrConflict) {
		t.Fatalf("ErrAlreadyExists must be distinguishable from ErrConflict")
	}

	got, _, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf(fmtGet, err)
	}
	if fx.Marker(got) != 1 {
		t.Fatalf("marker = %d after a refused create, want 1 unchanged", fx.Marker(got))
	}
}

// testCreateReturnsStoredRecord proves Create hands back the record it just
// stored, not a copy of what the caller passed in: its content matches a
// Get right after, and for a kind that mints an identity (fx.Identity),
// Create's own ID and CreatedAt already equal Get's — a caller never needs a
// second round trip to learn them (design D-2 of conversation-identity).
func testCreateReturnsStoredRecord[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	ctx := context.Background()
	key := fx.Key("create-returns-record")
	created, _, err := s.Create(ctx, key, fx.Edit(fx.New(), 7))
	if err != nil {
		t.Fatalf(fmtCreate, err)
	}
	if fx.Marker(created) != 7 {
		t.Fatalf("Create's returned record has marker %d, want 7", fx.Marker(created))
	}

	got, _, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf(fmtGet, err)
	}
	if fx.Marker(got) != 7 {
		t.Fatalf("Get after Create has marker %d, want 7", fx.Marker(got))
	}

	if fx.Identity == nil {
		return
	}
	id := fx.Identity
	if id.ID(created) == "" {
		t.Fatalf("Create's returned record has an empty ID, want the backend-minted identity")
	}
	if id.ID(created) != id.ID(got) {
		t.Fatalf("Create returned ID %q, Get right after returned %q", id.ID(created), id.ID(got))
	}
	if !id.CreatedAt(created).Equal(id.CreatedAt(got)) {
		t.Fatalf("Create returned CreatedAt %v, Get right after returned %v", id.CreatedAt(created), id.CreatedAt(got))
	}
}

// --- Requirement: Lookup is by key or by a declared index ---

func testEveryDeclaredIndex[T any](t *testing.T, s state.Collection[T], decl state.Decl[T], fx Fixture[T]) {
	if len(decl.Indexes) == 0 {
		t.Skip("this kind declares no index")
	}
	ctx := context.Background()
	// Built from what Create actually stored, never the fixture's own local
	// copy: an index over a backend-minted field (ByID) lists nothing on the
	// pre-create value, which carries no ID yet.
	stored := make([]Keyed[T], len(fx.Indexed))
	for i, kv := range fx.Indexed {
		created, _, err := s.Create(ctx, kv.Key, kv.Record)
		if err != nil {
			t.Fatalf("Create %q: %v", kv.Key, err)
		}
		stored[i] = Keyed[T]{Key: kv.Key, Record: created}
	}
	storedFx := fx
	storedFx.Indexed = stored
	for _, idx := range decl.Indexes {
		checkIndex(t, ctx, s, idx, storedFx)
	}
}

// checkIndex lists every value the fixture's pool puts under idx and requires
// exactly the keys that carry it.
func checkIndex[T any](t *testing.T, ctx context.Context, s state.Collection[T], idx state.Index[T], fx Fixture[T]) {
	groups := map[string][]state.Key{}
	for _, kv := range fx.Indexed {
		rec := kv.Record
		v, listed := idx.Value(&rec)
		if listed {
			groups[v] = append(groups[v], kv.Key)
		}
	}
	if len(groups) == 0 {
		t.Fatalf("index %q: the fixture's pool lists nothing under it — add a record that does", idx.Name())
	}
	for v, want := range groups {
		got, err := s.List(ctx, idx, v)
		if err != nil {
			t.Fatalf("List(%s, %q): %v", idx.Name(), v, err)
		}
		gotKeys := make([]state.Key, len(got))
		for i, r := range got {
			gotKeys[i] = fx.KeyOf(r)
		}
		if !sameKeySet(gotKeys, want) {
			t.Fatalf("List(%s, %q) = %v, want exactly %v", idx.Name(), v, gotKeys, want)
		}
	}
}

func testUnknownIndexRefused[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	_ = fx
	undeclared := state.NewIndex[T]("not-a-declared-index", func(*T) (string, bool) { return "", true })
	if _, err := s.List(context.Background(), undeclared, ""); !errors.Is(err, state.ErrUnknownIndex) {
		t.Fatalf("List with unknown index: got %v, want ErrUnknownIndex", err)
	}
}

// --- Requirement: The change feed is at-least-once and resumable ---

func testIdentityStableAndRenewed[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	ctx := context.Background()
	key := fx.Key("identity")
	before := time.Now().UTC().Add(-time.Minute)
	if _, _, err := s.Create(ctx, key, fx.New()); err != nil {
		t.Fatalf(fmtCreate, err)
	}

	first, rev, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf(fmtGet, err)
	}
	id := fx.Identity
	if id.ID(first) == "" {
		t.Fatalf("ID is empty, want an opaque non-empty identity")
	}
	if id.CreatedAt(first).Before(before) || id.CreatedAt(first).After(time.Now().Add(time.Minute)) {
		t.Fatalf("CreatedAt = %v, want about now", id.CreatedAt(first))
	}

	if _, err := s.Update(ctx, key, rev, fx.Edit(first, 1)); err != nil {
		t.Fatalf(fmtUpdate, err)
	}
	second, _, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf(fmtGet, err)
	}
	if id.ID(second) != id.ID(first) || !id.CreatedAt(second).Equal(id.CreatedAt(first)) {
		t.Fatalf("identity moved across an Update: %q %v -> %q %v", id.ID(first), id.CreatedAt(first), id.ID(second), id.CreatedAt(second))
	}

	if err := s.Delete(ctx, key); err != nil {
		t.Fatalf(fmtDelete, err)
	}
	if _, _, err := s.Create(ctx, key, fx.New()); err != nil {
		t.Fatalf("Create (recreate): %v", err)
	}
	third, _, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf(fmtGet, err)
	}
	if id.ID(third) == "" || id.ID(third) == id.ID(first) {
		t.Fatalf("recreated record ID = %q, want a new identity distinct from %q", id.ID(third), id.ID(first))
	}
}

func testIdentityCallerSuppliedIgnored[T any](t *testing.T, s state.Collection[T], fx Fixture[T]) {
	ctx := context.Background()
	key := fx.Key("identity-ignored")
	id := fx.Identity
	if _, _, err := s.Create(ctx, key, id.Forge(fx.New())); err != nil {
		t.Fatalf(fmtCreate, err)
	}

	got, rev, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf(fmtGet, err)
	}
	if id.ID(got) == "" {
		t.Fatalf("Create dropped identity entirely: %+v", got)
	}

	if _, err := s.Update(ctx, key, rev, id.Forge(fx.Edit(got, 1))); err != nil {
		t.Fatalf(fmtUpdate, err)
	}
	again, _, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf(fmtGet, err)
	}
	if id.ID(again) != id.ID(got) || !id.CreatedAt(again).Equal(id.CreatedAt(got)) {
		t.Fatalf("Update kept caller-supplied identity: %+v", again)
	}
}

// --- Requirement: Scope is fixed when the collection is constructed ---

func testScopeIsolation[T any](t *testing.T, openA, openB func() state.Collection[T], decl state.Decl[T], fx Fixture[T]) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	a, b := openA(), openB()
	key := fx.Key("shared-name")
	if _, _, err := a.Create(ctx, key, fx.New()); err != nil {
		t.Fatalf("Create on A: %v", err)
	}

	if _, _, err := b.Get(ctx, key); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("Get on B for A's key error = %v, want ErrNotFound", err)
	}

	if len(decl.Indexes) > 0 {
		listed, err := b.List(ctx, decl.Indexes[0], "")
		if err == nil {
			for _, r := range listed {
				if fx.KeyOf(r) == key {
					t.Fatalf("B's listing includes A's record")
				}
			}
		}
	}

	eventsB, err := b.Watch(ctx, "")
	if err != nil {
		t.Fatalf("Watch on B: %v", err)
	}
	select {
	case evt := <-eventsB:
		t.Fatalf("B's feed delivered an event from A's install: %+v", evt)
	case <-time.After(200 * time.Millisecond):
		// expected: nothing from A ever reaches B.
	}
}
