package modtest

import (
	"context"
	"strconv"
	"sync"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// MemoryCollection is a state.Collection held in memory: the "own state" a
// module's start test hands its entry. It honours the contract's
// compare-and-swap (Update and DeleteAt name a revision, a stale one is
// ErrConflict) and lists by a declared index. It is not a backend: Watch is
// refused, since a module that watches proves itself against a real one.
type MemoryCollection[T any] struct {
	decl state.Decl[T]

	mu   sync.Mutex
	next int
	recs map[state.Key]memRecord[T]
}

type memRecord[T any] struct {
	rec T
	rev state.Revision
}

// NewMemoryCollection builds an empty collection that lists by decl's
// indexes.
func NewMemoryCollection[T any](decl state.Decl[T]) *MemoryCollection[T] {
	return &MemoryCollection[T]{decl: decl, recs: map[state.Key]memRecord[T]{}}
}

// revise mints the next revision. The caller holds mu.
func (c *MemoryCollection[T]) revise() state.Revision {
	c.next++
	return state.Revision(strconv.Itoa(c.next))
}

// Get returns the record and its revision, or state.ErrNotFound.
func (c *MemoryCollection[T]) Get(_ context.Context, key state.Key) (T, state.Revision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.recs[key]
	if !ok {
		var zero T
		return zero, "", state.ErrNotFound
	}
	return r.rec, r.rev, nil
}

// Create stores a new record, or refuses with state.ErrAlreadyExists.
func (c *MemoryCollection[T]) Create(_ context.Context, key state.Key, rec T) (T, state.Revision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.recs[key]; ok {
		var zero T
		return zero, "", state.ErrAlreadyExists
	}
	rev := c.revise()
	c.recs[key] = memRecord[T]{rec: rec, rev: rev}
	return rec, rev, nil
}

// Update replaces the record at rev: state.ErrNotFound for a missing key,
// state.ErrConflict for a stale revision.
func (c *MemoryCollection[T]) Update(_ context.Context, key state.Key, rev state.Revision, rec T) (state.Revision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cur, ok := c.recs[key]
	if !ok {
		return "", state.ErrNotFound
	}
	if cur.rev != rev {
		return "", state.ErrConflict
	}
	next := c.revise()
	c.recs[key] = memRecord[T]{rec: rec, rev: next}
	return next, nil
}

// Delete removes the record. A missing one is state.ErrNotFound.
func (c *MemoryCollection[T]) Delete(_ context.Context, key state.Key) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.recs[key]; !ok {
		return state.ErrNotFound
	}
	delete(c.recs, key)
	return nil
}

// DeleteAt removes the record only at rev: state.ErrConflict when it moved.
func (c *MemoryCollection[T]) DeleteAt(_ context.Context, key state.Key, rev state.Revision) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cur, ok := c.recs[key]
	if !ok {
		return state.ErrNotFound
	}
	if cur.rev != rev {
		return state.ErrConflict
	}
	delete(c.recs, key)
	return nil
}

// List returns the records whose idx value equals value. An index the
// decl does not declare is state.ErrUnknownIndex, as on every backend.
func (c *MemoryCollection[T]) List(_ context.Context, idx state.Index[T], value string) ([]T, error) {
	if !c.decl.Declares(idx) {
		return nil, state.ErrUnknownIndex
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []T
	for _, r := range c.recs {
		rec := r.rec
		if got, ok := idx.Value(&rec); ok && got == value {
			out = append(out, rec)
		}
	}
	return out, nil
}

// Watch is refused: the in-memory collection has no change feed.
func (c *MemoryCollection[T]) Watch(context.Context, state.Revision) (<-chan state.Event[T], error) {
	return nil, kernel.Refuse(kernel.CodeUnavailable, "modtest: MemoryCollection has no change feed")
}

var _ state.Collection[struct{}] = (*MemoryCollection[struct{}])(nil)
