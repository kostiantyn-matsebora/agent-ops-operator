// Package iconsync triggers the manager's one fetch for a reference an
// authored object's own spec.icon names (entity-icons design D-11, task
// 20.4). A single Syncer is shared by every reconciler that reads a
// spec.icon field, so ten objects naming the same reference — whatever
// mix of kinds declares them — cost exactly one outbound fetch.
package iconsync

import (
	"context"

	"golang.org/x/sync/singleflight"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconfetch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// Outcome is what Sync found for ref. Attempted is false for a reference
// the fetch never runs for at all (empty, or aops: — iconfetch.NeedsFetch)
// or one the library already holds: neither case is a failure, and
// neither needs a Condition on the calling object (D-11: an aops:
// reference never reaches an IconLibrary, and the library-first rule
// means a held reference fetches nothing).
type Outcome struct {
	Attempted bool
	Failed    bool
	Message   string
}

// Syncer is the one fetch-and-store path every reconciler that reads a
// spec.icon field calls into. The zero value is not usable — New builds
// one wired to a library and the fetch's own bounds.
type Syncer struct {
	library state.IconLibrary
	config  iconfetch.Config
	group   singleflight.Group
	// fetchFn is iconfetch.Fetch in New, and only in New — a test in this
	// package overrides it to reach a local httptest server directly,
	// the same seam iconfetch's own tests use to get past the SSRF
	// floor every loopback test server would otherwise trip (fetch.go's
	// dialFunc). Sync's dedup and library-first logic is what every such
	// test actually verifies; the real network bounds are iconfetch's own.
	fetchFn func(ctx context.Context, ref string, cfg iconfetch.Config) (state.Icon, error)
}

// New builds a Syncer storing into library under cfg's fetch bounds.
func New(library state.IconLibrary, cfg iconfetch.Config) *Syncer {
	return &Syncer{library: library, config: cfg, fetchFn: iconfetch.Fetch}
}

// Sync fetches ref and stores it, unless the library already holds it or
// ref needs no fetch at all. A nil Syncer (a reconciler built without one,
// as every existing test of the six reconciled kinds already does) is a
// no-op — icon fetching is cosmetic, never a precondition those tests need
// to wire.
//
// Concurrent callers naming the same ref — across any reconciler, any
// kind — collapse onto one outbound fetch: the library-first check below
// catches a ref already stored by an earlier Sync, and singleflight
// collapses whichever race starts the SAME fetch before the first one's
// Put lands.
//
// A failure never overwrites what library already holds for ref — Put is
// only ever called on success, which is D-11's "keep the last good copy"
// read from the write side: there is nothing here that could discard it.
func (s *Syncer) Sync(ctx context.Context, ref string) Outcome {
	if s == nil || !iconfetch.NeedsFetch(ref) {
		return Outcome{}
	}
	if _, err := s.library.Get(ctx, state.Key(ref)); err == nil {
		return Outcome{}
	}
	_, err, _ := s.group.Do(ref, func() (any, error) {
		return nil, s.fetchAndStore(ctx, ref)
	})
	if err != nil {
		return Outcome{Attempted: true, Failed: true, Message: err.Error()}
	}
	return Outcome{Attempted: true}
}

// fetchAndStore runs inside the dedup group. It looks at the library again
// before it fetches, because the check in Sync and the group are two steps: a
// caller can pass the first while the library is empty, then enter the group
// only after an earlier caller's fetch has stored the logo and the group has
// forgotten it. Without this second look that late caller fetches again, and
// ten syncs of one reference cost more than one fetch.
func (s *Syncer) fetchAndStore(ctx context.Context, ref string) error {
	if _, err := s.library.Get(ctx, state.Key(ref)); err == nil {
		return nil
	}
	icon, err := s.fetchFn(ctx, ref, s.config)
	if err != nil {
		return err
	}
	return s.library.Put(ctx, state.Key(ref), icon)
}
