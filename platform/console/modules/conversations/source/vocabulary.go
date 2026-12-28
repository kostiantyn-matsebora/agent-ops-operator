package source

import (
	"context"
	"sync"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/channelclient"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
)

// Vocabulary reads the manager's list of what a person may type, and tells its
// subscribers when the manager says that list moved.
//
// A command-menu surface learns of a change from the ops long-poll's revision,
// never a timer: the manager has no other way to dial an otherwise idle adapter.
type Vocabulary struct {
	mgr *core.Manager

	mu       sync.Mutex
	revision string
	nextID   int
	subs     map[int]chan struct{}
}

// NewVocabulary wraps the manager client.
func NewVocabulary(mgr *core.Manager) *Vocabulary {
	return &Vocabulary{mgr: mgr, subs: map[int]chan struct{}{}}
}

// Fetch reads GET /channel/vocabulary.
func (v *Vocabulary) Fetch(ctx context.Context) (channelclient.Vocabulary, error) {
	return v.mgr.Vocabulary(ctx)
}

// NoteRevision records the long-poll's current revision and wakes every
// subscriber the first time it CHANGES, never on the first observation, which a
// fresh snapshot fetch already covers.
func (v *Vocabulary) NoteRevision(revision string) {
	if revision == "" {
		return
	}
	v.mu.Lock()
	changed := v.revision != "" && v.revision != revision
	v.revision = revision
	var wake []chan struct{}
	if changed {
		for _, ch := range v.subs {
			wake = append(wake, ch)
		}
	}
	v.mu.Unlock()
	for _, ch := range wake {
		select {
		case ch <- struct{}{}:
		default: // already has an unconsumed notification queued
		}
	}
}

// Subscribe notifies on every revision change.
func (v *Vocabulary) Subscribe() (<-chan struct{}, func()) {
	v.mu.Lock()
	defer v.mu.Unlock()
	id := v.nextID
	v.nextID++
	ch := make(chan struct{}, 1)
	v.subs[id] = ch
	return ch, func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		if cur, ok := v.subs[id]; ok {
			delete(v.subs, id)
			close(cur)
		}
	}
}
