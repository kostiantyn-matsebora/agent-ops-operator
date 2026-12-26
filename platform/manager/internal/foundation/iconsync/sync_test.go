package iconsync

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconfetch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// fakeLibrary is a minimal, local state.IconLibrary — the interface is two
// methods, and no shipped backend (kube/nats) belongs in a package that
// tests only the trigger/dedup logic sitting in front of either one.
type fakeLibrary struct {
	mu    sync.Mutex
	icons map[state.Key]state.Icon
}

func newFakeLibrary() *fakeLibrary {
	return &fakeLibrary{icons: map[state.Key]state.Icon{}}
}

func (f *fakeLibrary) Put(_ context.Context, ref state.Key, icon state.Icon) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.icons[ref] = icon
	return nil
}

func (f *fakeLibrary) Get(_ context.Context, ref state.Key) (state.Icon, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	icon, ok := f.icons[ref]
	if !ok {
		return state.Icon{}, errors.New("not found")
	}
	return icon, nil
}

// countingFetch stands in for iconfetch.Fetch itself: iconfetch's own test
// suite already proves the real fetch's bounds (Accept, Content-Type, size
// cap, timeout, redirects, the SSRF floor — which refuses every loopback
// httptest server a package-local test could stand up). This package owns
// a different contract — Sync's library-first check and its dedup of a
// race on one reference — so its tests count calls into a stub rather than
// routing through the real network path a second time.
func countingFetch(hits *int64) func(ctx context.Context, ref string, cfg iconfetch.Config) (state.Icon, error) {
	return func(ctx context.Context, ref string, cfg iconfetch.Config) (state.Icon, error) {
		atomic.AddInt64(hits, 1)
		return state.Icon{ContentType: "image/svg+xml", Data: []byte("<svg></svg>"), FetchedAt: time.Now().UTC()}, nil
	}
}

func failingFetch(hits *int64) func(ctx context.Context, ref string, cfg iconfetch.Config) (state.Icon, error) {
	return func(ctx context.Context, ref string, cfg iconfetch.Config) (state.Icon, error) {
		atomic.AddInt64(hits, 1)
		return state.Icon{}, errors.New("fetch failed")
	}
}

func TestNewWiresTheRealIconfetchFetch(t *testing.T) {
	s := New(newFakeLibrary(), iconfetch.DefaultConfig())
	got := reflect.ValueOf(s.fetchFn).Pointer()
	want := reflect.ValueOf(iconfetch.Fetch).Pointer()
	if got != want {
		t.Fatalf("New wires a fetchFn other than iconfetch.Fetch")
	}
}

func TestSyncIsANoOpForAnAopsOrEmptyReference(t *testing.T) {
	var hits int64
	lib := newFakeLibrary()
	s := New(lib, iconfetch.DefaultConfig())
	s.fetchFn = countingFetch(&hits)

	for _, ref := range []string{"", "aops:kubernetes"} {
		outcome := s.Sync(context.Background(), ref)
		if outcome.Attempted {
			t.Fatalf("Sync(%q): Attempted = true, want false", ref)
		}
	}
	if atomic.LoadInt64(&hits) != 0 {
		t.Fatalf("hits = %d, want 0 — neither reference should reach the fetch at all", hits)
	}
}

func TestSyncIsANoOpOnANilSyncer(t *testing.T) {
	var s *Syncer
	outcome := s.Sync(context.Background(), "mdi:kubernetes")
	if outcome.Attempted || outcome.Failed {
		t.Fatalf("Sync on a nil Syncer = %+v, want the zero Outcome", outcome)
	}
}

func TestSyncFetchesAndStoresANewReference(t *testing.T) {
	var hits int64
	lib := newFakeLibrary()
	s := New(lib, iconfetch.DefaultConfig())
	s.fetchFn = countingFetch(&hits)

	outcome := s.Sync(context.Background(), "mdi:kubernetes")
	if !outcome.Attempted || outcome.Failed {
		t.Fatalf("Sync = %+v, want Attempted and not Failed", outcome)
	}
	if atomic.LoadInt64(&hits) != 1 {
		t.Fatalf("hits = %d, want 1", hits)
	}
	if _, err := lib.Get(context.Background(), "mdi:kubernetes"); err != nil {
		t.Fatalf("Get after Sync: %v", err)
	}
}

// TestSyncOfTheSameReferenceTenTimesCostsExactlyOneFetch pins D-11's own
// requirement at the trigger layer: "ten objects naming mdi:kubernetes cost
// one fetch, whichever object's write reaches it first" — task 20.4's own
// verification clause. Ten goroutines race Sync for one reference; the
// library-first check and the singleflight dedup inside Sync must leave
// the underlying fetch called exactly once however the race lands.
func TestSyncOfTheSameReferenceTenTimesCostsExactlyOneFetch(t *testing.T) {
	var hits int64
	lib := newFakeLibrary()
	s := New(lib, iconfetch.DefaultConfig())
	s.fetchFn = countingFetch(&hits)

	const n = 10
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			s.Sync(context.Background(), "mdi:kubernetes")
		}()
	}
	wg.Wait()

	if got := atomic.LoadInt64(&hits); got != 1 {
		t.Fatalf("fetch calls = %d, want exactly 1", got)
	}
}

func TestSyncOfAlreadyHeldReferenceFetchesNothing(t *testing.T) {
	var hits int64
	lib := newFakeLibrary()
	s := New(lib, iconfetch.DefaultConfig())
	s.fetchFn = countingFetch(&hits)

	if outcome := s.Sync(context.Background(), "mdi:kubernetes"); outcome.Failed {
		t.Fatalf("first Sync failed: %+v", outcome)
	}
	if got := atomic.LoadInt64(&hits); got != 1 {
		t.Fatalf("after the first Sync, hits = %d, want 1", got)
	}

	if outcome := s.Sync(context.Background(), "mdi:kubernetes"); outcome.Attempted {
		t.Fatalf("second Sync of an already-held reference: Attempted = true, want false")
	}
	if got := atomic.LoadInt64(&hits); got != 1 {
		t.Fatalf("after the second Sync, hits = %d, want still 1", got)
	}
}

func TestSyncReportsFailureWithoutTouchingAnyPreviousCopy(t *testing.T) {
	var hits int64
	lib := newFakeLibrary()
	s := New(lib, iconfetch.DefaultConfig())
	s.fetchFn = failingFetch(&hits)

	outcome := s.Sync(context.Background(), "mdi:kubernetes")
	if !outcome.Attempted || !outcome.Failed || outcome.Message == "" {
		t.Fatalf("Sync against a failing fetch = %+v, want Attempted, Failed and a Message", outcome)
	}
	if atomic.LoadInt64(&hits) != 1 {
		t.Fatalf("hits = %d, want 1", hits)
	}
	if _, err := lib.Get(context.Background(), "mdi:kubernetes"); err == nil {
		t.Fatalf("a failed fetch must not store anything under the reference")
	}
}
