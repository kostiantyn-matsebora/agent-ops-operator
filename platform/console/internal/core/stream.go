package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"
)

// The live stream, GET /api/stream: ONE server-sent-event connection per
// browser, multiplexing every feed a component registers. The core owns the
// connection, the framing, the keepalive and the first `resync`; a component
// owns only what it emits. The browser never holds a connection per module, and
// the core holds one upstream connection per source however many browsers listen.

const (
	// StreamKeepalive is how often an idle connection is written to, so a proxy
	// does not time it out.
	StreamKeepalive = 20 * time.Second

	sseEventResync = "resync"
	resyncReason   = "connected"
)

// Emit writes one event to the connection; it returns false once the
// connection is gone, and the feed must return.
type Emit func(event string, payload any) bool

// Feed produces events for one connection until ctx ends. It receives the
// request so a feed can answer per viewer (the identity is on its context).
type Feed func(ctx context.Context, r *http.Request, emit Emit)

// Stream is the live-update endpoint and the registry of its feeds.
type Stream struct {
	cursor func() string

	mu    sync.RWMutex
	feeds []Feed
}

// NewStream builds a stream. cursor names where the activity feed stands, sent
// with the first `resync`; nil sends none.
func NewStream(cursor func() string) *Stream {
	return &Stream{cursor: cursor}
}

// Add registers a feed. Feeds added after a connection opened reach only
// connections opened later.
func (s *Stream) Add(f Feed) {
	s.mu.Lock()
	s.feeds = append(s.feeds, f)
	s.mu.Unlock()
}

// SubscribedFeed adapts a subscribe function (the shape of Cache, ActivityWindow
// and a transcript store) into a Feed that emits event for every value,
// projected per request. project may return nil to skip a value.
func SubscribedFeed[T any](event string, subscribe func() (<-chan T, func()), project func(*http.Request, T) any) Feed {
	return func(ctx context.Context, r *http.Request, emit Emit) {
		ch, cancel := subscribe()
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case v, ok := <-ch:
				if !ok || !emitProjected(r, emit, event, v, project) {
					return
				}
			}
		}
	}
}

// emitProjected sends one value; it returns false once the connection is gone.
// A value the projection skips is not an end of the feed.
func emitProjected[T any](r *http.Request, emit Emit, event string, v T, project func(*http.Request, T) any) bool {
	payload := any(v)
	if project != nil {
		payload = project(r, v)
	}
	if payload == nil {
		return true
	}
	return emit(event, payload)
}

// ServeHTTP serves the connection. It tells the client to load a fresh snapshot
// before streaming, so a reconnect and a first connect are identical, which is
// what makes a missed event a non-incident.
func (s *Stream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		WriteError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	writeStreamHeaders(w)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	conn := &connection{w: w, flusher: flusher, cancel: cancel}

	resync := map[string]any{"reason": resyncReason}
	if s.cursor != nil {
		resync["cursor"] = s.cursor()
	}
	if !conn.emit(sseEventResync, resync) {
		return
	}

	var wg sync.WaitGroup
	for _, f := range s.snapshot() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f(ctx, r, conn.emit)
		}()
	}
	conn.keepAlive(ctx)
	cancel() // a feed returns on ctx; wait for them before the handler does
	wg.Wait()
}

func (s *Stream) snapshot() []Feed {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Feed(nil), s.feeds...)
}

func writeStreamHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set(headerContentType, mimeEventStream)
	h.Set(headerCacheControl, "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set(headerXAccelBuffering, "no") // proxies must not buffer SSE
	w.WriteHeader(http.StatusOK)
}

// connection serialises the writes of every feed onto one response.
type connection struct {
	mu      sync.Mutex
	w       io.Writer
	flusher http.Flusher
	cancel  context.CancelFunc
}

func (c *connection) write(frame string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := io.WriteString(c.w, frame); err != nil {
		c.cancel()
		return false
	}
	c.flusher.Flush()
	return true
}

func (c *connection) emit(event string, payload any) bool {
	b, err := json.Marshal(payload)
	if err != nil {
		return true // a value that cannot be encoded is skipped, not fatal
	}
	return c.write("event: " + event + "\ndata: " + string(b) + "\n\n")
}

// keepAlive writes a comment on every tick until the connection ends.
func (c *connection) keepAlive(ctx context.Context) {
	tick := time.NewTicker(StreamKeepalive)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if !c.write(": keepalive\n\n") {
				return
			}
		}
	}
}
