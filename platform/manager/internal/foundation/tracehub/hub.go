// Package tracehub is the manager's in-process fan-out for a run's live
// trace (runtime-trace design D1/D3): one publisher — the conversations
// module's POST /work/trace handler — and many per-connection subscribers —
// the channels module's own GET /channel/trace/stream handler, reached
// through httpapi. It holds no domain rule, no persistence and not even a
// ring buffer, so it lives here beside internal/foundation/state's other
// generic mechanics rather than in either module: a module is reached
// through its contract alone (manager-modulith design D9), and this is
// nobody's module to reach through — it is mechanics a producer and a
// consumer both import directly, exactly as both already import
// internal/foundation/state.
//
// Lossy by construction (OPS-27, design D3): a subscriber whose own queue is
// full drops the event rather than ever block Publish — the runtime posting
// a trace must never wait on a slow subscriber (RT-6/D7), and one slow
// subscriber must never delay another.
package tracehub

import (
	"context"
	"sync"
)

// QueueSize bounds one subscriber's own backlog. Publish drops an event for
// a subscriber already this far behind (OPS-27) rather than wait for it —
// small on purpose: a console behind by this many trace lines is already
// past the point an exact replay would help, and there is none.
const QueueSize = 64

// Event is one opaque trace event the hub carries from Publish to every
// Subscribe whose Reach admits it. Data is exactly the bytes a subscriber
// receives — the hub decides nothing about the wire shape (the channel
// adapter contract's MGR-16: forwarded byte for byte).
type Event struct {
	// Conversation is the one fact the hub acts on: the conversation ID this
	// event belongs to, checked against each subscriber's own Reach.
	Conversation string
	Data         []byte
}

// Reach decides, fresh on every Publish, whether one subscriber may see
// conversation's trace. Scope is design D5/MGR-17's business, never the
// hub's — the hub calls it synchronously and holds no state of its own, so a
// conversation caused after a subscriber connected (a Coordinator member) is
// visible the moment its own run traces, with nothing to go stale.
type Reach func(ctx context.Context, conversation string) bool

// subscriber is one open connection's feed and the Reach that scopes it.
type subscriber struct {
	ch    chan Event
	reach Reach
}

// Hub is the fan-out. The zero value has no subscribers and Publish is then
// a no-op, so a nil *Hub — a module composed without one, a test that never
// builds one — stays inert rather than panicking, the same rule
// internal/foundation/activity's nil log follows.
type Hub struct {
	mu   sync.Mutex
	subs map[int]*subscriber
	next int
}

// New builds an empty Hub.
func New() *Hub { return &Hub{subs: map[int]*subscriber{}} }

// Subscribe opens one connection's bounded feed, scoped by reach for its
// whole life. The channel is read-only and is NEVER closed: the caller's own
// ctx is what ends the subscription (every goroutine here is owned by ctx),
// so a consumer selects on ctx.Done() to know when to stop, the same
// convention every other stream in this package already follows — closing
// the channel too would need to be race-free against a concurrent Publish,
// which not closing it sidesteps entirely. A nil Hub or a nil reach returns
// a nil channel: a receive on it never fires, so the subscription is simply
// inert.
func (h *Hub) Subscribe(ctx context.Context, reach Reach) <-chan Event {
	if h == nil || reach == nil {
		return nil
	}
	s := &subscriber{ch: make(chan Event, QueueSize), reach: reach}
	h.mu.Lock()
	id := h.next
	h.next++
	h.subs[id] = s
	h.mu.Unlock()
	go func() {
		<-ctx.Done()
		h.mu.Lock()
		delete(h.subs, id)
		h.mu.Unlock()
	}()
	return s.ch
}

// Publish fans e out to every current subscriber whose Reach admits it.
// Dropping it for a subscriber whose own queue is already full (OPS-27)
// never blocks this call — the caller is the conversations module's
// POST /work/trace handler, already answering the runtime's own request, and
// must stay exactly as fast whether anyone is subscribed or not.
func (h *Hub) Publish(ctx context.Context, e Event) {
	if h == nil {
		return
	}
	h.mu.Lock()
	snapshot := make([]*subscriber, 0, len(h.subs))
	for _, s := range h.subs {
		snapshot = append(snapshot, s)
	}
	h.mu.Unlock()
	for _, s := range snapshot {
		if !s.reach(ctx, e.Conversation) {
			continue
		}
		select {
		case s.ch <- e:
		default: // the subscriber's queue is full: drop for it, never wait
		}
	}
}
