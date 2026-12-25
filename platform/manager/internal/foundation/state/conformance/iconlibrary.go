package conformance

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// RunIconLibrary executes every state.IconLibrary scenario against an
// IconLibrary open constructs fresh for each leaf.
func RunIconLibrary(t *testing.T, open func() state.IconLibrary) {
	t.Helper()

	t.Run("PutGetRoundTrip", func(t *testing.T) { testIconRoundTrip(t, open()) })
	t.Run("PutUpsertsInPlace", func(t *testing.T) { testIconUpsert(t, open()) })
	t.Run("GetOnMissingRefIsNotFound", func(t *testing.T) { testIconGetMissing(t, open()) })
	t.Run("TenRefsNamingTheSameReferenceShareOneEntry", func(t *testing.T) { testIconSharedByReference(t, open()) })
}

func fixtureIcon() state.Icon {
	return state.Icon{ContentType: "image/svg+xml", Data: []byte("<svg><path d=\"M0 0\"/></svg>"), FetchedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func testIconRoundTrip(t *testing.T, s state.IconLibrary) {
	ctx := context.Background()
	ref := state.Key("mdi:kubernetes")
	want := fixtureIcon()
	if err := s.Put(ctx, ref, want); err != nil {
		t.Fatalf("Put: %v", err)
	}
	got, err := s.Get(ctx, ref)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Get: got %+v, want %+v", got, want)
	}
}

func testIconUpsert(t *testing.T, s state.IconLibrary) {
	ctx := context.Background()
	ref := state.Key("mdi:upsert")
	first := fixtureIcon()
	if err := s.Put(ctx, ref, first); err != nil {
		t.Fatalf("Put first: %v", err)
	}
	second := first
	second.ContentType = "image/png"
	second.Data = []byte{0x89, 0x50, 0x4e, 0x47}
	second.FetchedAt = first.FetchedAt.Add(time.Hour)
	if err := s.Put(ctx, ref, second); err != nil {
		t.Fatalf("Put second: %v", err)
	}
	got, err := s.Get(ctx, ref)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !reflect.DeepEqual(got, second) {
		t.Fatalf("Get after upsert: got %+v, want %+v", got, second)
	}
}

func testIconGetMissing(t *testing.T, s state.IconLibrary) {
	if _, err := s.Get(context.Background(), state.Key("never-fetched")); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("Get on missing ref: got %v, want ErrNotFound", err)
	}
}

// testIconSharedByReference pins the one-fetch-for-ten-objects property at
// the storage layer: whichever of ten objects names the reference first,
// every later Get of the SAME reference reads back the one entry a single
// Put wrote, rather than each caller needing its own slot.
func testIconSharedByReference(t *testing.T, s state.IconLibrary) {
	ctx := context.Background()
	ref := state.Key("mdi:shared-by-ten")
	want := fixtureIcon()
	if err := s.Put(ctx, ref, want); err != nil {
		t.Fatalf("Put: %v", err)
	}
	for i := 0; i < 10; i++ {
		got, err := s.Get(ctx, ref)
		if err != nil {
			t.Fatalf("Get %d: %v", i, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Get %d: got %+v, want %+v", i, got, want)
		}
	}
}
