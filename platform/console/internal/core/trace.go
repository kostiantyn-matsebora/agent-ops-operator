package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"sync"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
)

// The console's consumer of the manager's live run trace
// (docs/contracts/channel-adapter.md's GET /channel/trace/stream,
// runtime-trace design D1/D3/D5).
//
// ONE upstream connection, fanned out to N browsers — the same shape
// ActivityWindow uses for the manager's activity stream. Unlike that feed,
// this one holds NOTHING of its own: the manager already keeps no ring and
// offers no replay (design D3 — "the manager fans out and keeps nothing"),
// and the console's relay must not reintroduce either. A browser is the
// only place a run's trace is held, for the life of its own tab (design
// D10) — this feed exists only to move one event from the manager's
// connection to every subscriber's channel, never to remember it.
//
// Subscribing IS the opt-in (design D5): the manager scopes what this feed
// receives to the console's own adapter identity (every conversation, if
// its ChannelAdapter CR declares stateAccess, else the conversations bound
// to its channels and the members they caused) — this feed applies no
// further filtering of its own, by conversation or otherwise. A browser
// tab filters to the one conversation it is displaying, client-side.

// TraceEvent is the kernel's shape for one trace line, read verbatim off
// the manager's stream.
type TraceEvent = kernel.TraceEvent

// eventTrace is the one SSE event name the manager's trace stream carries
// (besides its keep-alive comment, which names no event at all).
const eventTrace = "trace"

// traceSubscriberBuffer bounds one browser's own backlog. A full buffer
// drops rather than blocks — OPS-27 extends to this hop too: a slow browser
// must never stall the upstream reader or another browser.
const traceSubscriberBuffer = 256

// TraceFeed is the one upstream connection to the manager's trace stream,
// multiplexed to every browser's own /api/stream connection via Subscribe.
type TraceFeed struct {
	mgr     *Manager
	adapter string

	subMu  sync.Mutex
	subs   map[int]chan TraceEvent
	nextID int
}

// NewTraceFeed builds the feed. adapter is the console's own ChannelAdapter
// name — the routing key the manager scopes reach by (design D5).
func NewTraceFeed(mgr *Manager, adapter string) *TraceFeed {
	return &TraceFeed{mgr: mgr, adapter: adapter, subs: map[int]chan TraceEvent{}}
}

// Run keeps one SSE connection to the manager's trace stream open,
// reconnecting with backoff on a drop. There is no cursor to resume from —
// the contract defines none, and design D1/D4 says a gap is visible, never
// repaired — so a reconnect simply starts seeing events again from
// wherever it lands; whatever crossed the stream while it was down is gone.
func (f *TraceFeed) Run(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		err := f.stream(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("trace stream: %v (reconnecting in %s)", err, backoff)
			SleepCtx(ctx, backoff)
			backoff = nextBackoff(backoff)
			continue
		}
		backoff = time.Second
	}
}

func (f *TraceFeed) stream(ctx context.Context) error {
	path := "/channel/trace/stream?adapter=" + url.QueryEscape(f.adapter)
	resp, err := f.mgr.stream(ctx, path)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if err := ScanSSE(ctx, resp.Body, f.applyFrame); err != nil {
		return fmt.Errorf("read trace stream: %w", err)
	}
	return nil
}

// applyFrame applies one frame of the manager's trace stream: a `trace`
// event decodes into one TraceEvent and is published to every subscriber.
// Any other event, or one that does not decode, is skipped — never fatal to
// the connection, matching stream.go's own "payload nil means skip, not an
// error" convention.
func (f *TraceFeed) applyFrame(fr SSEFrame) error {
	if fr.Event != eventTrace {
		return nil
	}
	var e TraceEvent
	if err := json.Unmarshal(fr.Data, &e); err == nil {
		f.publish(e)
	}
	return nil
}

// Subscribe returns a live feed of trace events for the browser stream, plus
// its cancel. Buffered and lossy for the same reason the activity feed's is:
// a slow browser must never stall the upstream reader or another browser.
func (f *TraceFeed) Subscribe() (<-chan TraceEvent, func()) {
	f.subMu.Lock()
	defer f.subMu.Unlock()
	id := f.nextID
	f.nextID++
	ch := make(chan TraceEvent, traceSubscriberBuffer)
	f.subs[id] = ch
	return ch, func() {
		f.subMu.Lock()
		defer f.subMu.Unlock()
		if cur, ok := f.subs[id]; ok {
			delete(f.subs, id)
			close(cur)
		}
	}
}

func (f *TraceFeed) publish(e TraceEvent) {
	f.subMu.Lock()
	defer f.subMu.Unlock()
	for _, ch := range f.subs {
		select {
		case ch <- e:
		default: // dropped: a slow browser must never stall another subscriber
		}
	}
}
