package httptransport

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
)

// Stream is the SSE binding for a streaming query: decode builds the params
// for a resume cursor, the processor opens the feed, encode turns each event
// into a frame, and ServeSSE owns the mechanics (design D17). A stale cursor
// the feed refuses is reopened from zero and announced as a resync.
func Stream[Q, E any](p *query.Processor, decode func(r *http.Request, resume string) (Q, error), encode func(E) Frame, keepAlive time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		open := func(ctx context.Context, resume string) (<-chan Frame, error) {
			q, err := decode(r, resume)
			if err != nil {
				return nil, err
			}
			feed, err := query.ExecuteStream[Q, E](p, ctx, q)
			if err != nil {
				return nil, err
			}
			out := make(chan Frame)
			go func() {
				defer close(out)
				for e := range feed {
					select {
					case out <- encode(e):
					case <-ctx.Done():
						return
					}
				}
			}()
			return out, nil
		}
		ServeSSE(w, r, keepAlive, 0, open)
	}
}

// Frame is one server-sent event: its name, an optional id (the resume
// cursor) and its JSON-encoded data.
type Frame struct {
	Event string
	ID    string
	Data  []byte
}

// WriteSSEFrame writes one frame in the text/event-stream grammar.
// WriteSSEFrame writes one frame in the text/event-stream grammar, returning
// the write error so a caller pumping its own loop can detect a dead
// connection. The caller flushes.
func WriteSSEFrame(w http.ResponseWriter, f Frame) error {
	if f.ID != "" {
		_, err := fmt.Fprintf(w, "event: %s\nid: %s\ndata: %s\n\n", f.Event, f.ID, f.Data)
		return err
	}
	_, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", f.Event, f.Data)
	return err
}

// WriteSSEKeepAlive writes the SSE comment line that keeps an idle connection
// open, returning the write error. The caller flushes.
func WriteSSEKeepAlive(w http.ResponseWriter) error {
	_, err := fmt.Fprint(w, ": keep-alive\n\n")
	return err
}

// EventResync is the SSE event telling a consumer its cursor is stale and it
// must re-read snapshots. It is the library's own generic resync signal.
const EventResync = "resync"

// DefaultKeepAlive is the interval between keep-alive comments on an idle
// stream.
const DefaultKeepAlive = 20 * time.Second

// ServeSSE is the generic SSE mechanic every streaming query shares
// (design D17), generalizing the manager's streamSSE. open returns the feed
// for a resume cursor; a stale cursor that open refuses is reopened from the
// zero cursor and announced as a resync. It writes the text/event-stream
// headers and flushes immediately, ticks a keep-alive, pumps frames, and on a
// feed that closes while the connection is live sends a resync so a reader
// relists rather than freezing on a stale cursor. A feed may itself emit a
// resync Frame mid-stream (a subscriber that fell behind); ServeSSE pumps it
// like any other frame.
//
// writeDeadline, when positive, bounds each frame's write so a client gone
// without a FIN fails the write instead of blocking on TCP. onlySince guards
// the query string: a stream takes only "since". The leader-proxy fallback is
// the component's, not this mechanic's.
func ServeSSE(w http.ResponseWriter, r *http.Request, keepAlive, writeDeadline time.Duration, open func(ctx context.Context, resume string) (<-chan Frame, error)) {
	if !onlySince(w, r) {
		return
	}
	PumpSSE(w, r, keepAlive, writeDeadline, open)
}

// PumpSSE is ServeSSE without the query-string guard, for a stream whose
// endpoint takes parameters of its own (an adapter name, a contract version)
// and has already validated them. Everything else is ServeSSE's mechanic.
func PumpSSE(w http.ResponseWriter, r *http.Request, keepAlive, writeDeadline time.Duration, open func(ctx context.Context, resume string) (<-chan Frame, error)) {
	ctx := r.Context()
	resume := r.URL.Query().Get("since")
	frames, err := open(ctx, resume)
	resync := false
	if err != nil {
		resync = true
		frames, err = open(ctx, "")
		if err != nil {
			WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	// nginx buffers text/event-stream by default, turning a live stream into a
	// batch delivered when the connection closes.
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	if resync {
		WriteSSEFrame(w, Frame{Event: EventResync, Data: []byte("{}")})
		flusher.Flush()
	}
	if keepAlive <= 0 {
		keepAlive = DefaultKeepAlive
	}
	rc := http.NewResponseController(w)
	write := func(f func() error) bool {
		if writeDeadline > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(writeDeadline))
		}
		return f() == nil
	}
	tick := time.NewTicker(keepAlive)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if !write(func() error { return WriteSSEKeepAlive(w) }) {
				return
			}
			flusher.Flush()
		case f, ok := <-frames:
			if !ok {
				if ctx.Err() == nil {
					WriteSSEFrame(w, Frame{Event: EventResync, Data: []byte("{}")})
					flusher.Flush()
				}
				return
			}
			if !write(func() error { return WriteSSEFrame(w, f) }) {
				return
			}
			flusher.Flush()
		}
	}
}

func onlySince(w http.ResponseWriter, r *http.Request) bool {
	for key := range r.URL.Query() {
		if key != "since" {
			WriteJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("unknown query parameter %q", key)})
			return false
		}
	}
	return true
}