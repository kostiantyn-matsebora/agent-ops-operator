// Activity endpoints: the manager's per-hop telemetry, replayed by cursor and
// streamed over SSE.
//
//	GET  /activity?since=&limit=   bounded replay from the ring buffer
//	GET  /activity/stream          SSE, one event per hop, each with its cursor
//	POST /activity                 adapter-reported hops (delivery confirmation)
//
// All three sit under the adapter bearer scheme. THIS IS NOT A SIGNAL SURFACE:
// nothing posted here creates a Conversation, appends an input, or writes any
// Kubernetes object. agent-ops' own machinery reports STATUS, never SIGNAL —
// routing telemetry back through ingest is the loop the no-signal-loops
// invariant exists to prevent, and keeping the two surfaces apart is what makes
// that structural rather than a rule to remember.
package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
)

const errActivityDisabled = "activity telemetry is disabled"

// eventActivity is the SSE event carrying one activity record.
const eventActivity = "activity"

// activityResponse is the replay envelope. `resync` is the load-bearing field:
// a client whose cursor has been evicted is TOLD so, rather than handed a
// shorter list it would mistake for continuity.
type activityResponse struct {
	Events []activity.Event `json:"events"`
	Cursor string           `json:"cursor"`
	Resync bool             `json:"resync"`
}

// Reasons an activity stream tells its consumer to re-read snapshots.
const (
	reasonCursorEvicted = "requested cursor is older than the buffer holds; re-read snapshots"
	reasonStreamLagged  = "stream fell behind and dropped events; re-read snapshots"
	fieldReason         = "reason"
)

func (s *Server) handleActivityStream(w http.ResponseWriter, r *http.Request) {
	if s.Activity == nil {
		httptransport.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{fieldError: errActivityDisabled})
		return
	}
	// Same reasoning as handleActivity: leaderProxyMiddleware already tried
	// the leader. httputil.ReverseProxy flushes text/event-stream writes
	// immediately (stdlib default since Go 1.20), so when that attempt DOES
	// succeed the SSE stream relays live, not batched. Reaching this line means
	// it didn't, so this replica serves its own buffer instead.
	httptransport.ServeSSE(w, r, s.keepAlive(), 0, s.openActivityFeed)
}

// openActivityFeed is the activity stream's per-connection feed: the backlog
// from the resume cursor, then live events, with a resync whenever the
// subscriber fell behind.
func (s *Server) openActivityFeed(ctx context.Context, resume string) (<-chan httptransport.Frame, error) {
	// Subscribe BEFORE replaying, so an event landing between the two is
	// duplicated rather than lost. Cursors make a duplicate harmless; a gap is
	// not.
	sub := s.Activity.Subscribe()
	backlog, resync := s.Activity.Since(resume, 0)
	out := make(chan httptransport.Frame)
	go func() {
		defer close(out)
		defer sub.Close()
		send := frameSender(ctx, out)
		if resync && !send(activityFrame(httptransport.EventResync, map[string]string{fieldReason: reasonCursorEvicted})) {
			return
		}
		if !replayActivity(send, backlog) {
			return
		}
		s.relayActivity(ctx, sub, send)
	}()
	return out, nil
}

// frameSender returns a send that delivers one frame or reports false once the
// feed's context is done.
func frameSender(ctx context.Context, out chan<- httptransport.Frame) func(httptransport.Frame) bool {
	return func(f httptransport.Frame) bool {
		select {
		case out <- f:
			return true
		case <-ctx.Done():
			return false
		}
	}
}

// replayActivity sends the backlog. False when a send failed and the feed is
// done.
func replayActivity(send func(httptransport.Frame) bool, backlog []activity.Event) bool {
	for i := range backlog {
		if !send(activityFrame(eventActivity, backlog[i])) {
			return false
		}
	}
	return true
}

// relayActivity sends live events until the context ends or a send fails, and
// tells a lagging subscriber to resync on every keep-alive tick.
func (s *Server) relayActivity(ctx context.Context, sub *activity.Subscription, send func(httptransport.Frame) bool) {
	lagCheck := time.NewTicker(s.keepAlive())
	defer lagCheck.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-sub.Events():
			if !send(activityFrame(eventActivity, e)) {
				return
			}
		case <-lagCheck.C:
			// The subscriber fell behind and events were dropped for it.
			// Telling it to resync is the whole difference between a console
			// that is stale and one that is wrong.
			if sub.Lagged() && !send(activityFrame(httptransport.EventResync, map[string]string{fieldReason: reasonStreamLagged})) {
				return
			}
		}
	}
}

// activityFrame encodes one payload as an SSE frame; an unmarshalable payload
// becomes an empty object rather than a dropped stream.
func activityFrame(event string, payload any) httptransport.Frame {
	body, err := json.Marshal(payload)
	if err != nil {
		body = []byte("{}")
	}
	return httptransport.Frame{Event: event, Data: body}
}

// reportedEvent is the subset of an event an adapter may report. Cursor, TS and
// the reporting adapter are assigned here — an adapter supplies observations,
// never identity or ordering.
type reportedEvent struct {
	Kind         string            `json:"kind"`
	From         *activity.NodeRef `json:"from,omitempty"`
	To           *activity.NodeRef `json:"to,omitempty"`
	Status       string            `json:"status,omitempty"`
	Conversation string            `json:"conversation,omitempty"`
	OpID         string            `json:"opId,omitempty"`
	LatencyMs    int64             `json:"latencyMs,omitempty"`
	Detail       string            `json:"detail,omitempty"`
	// Adapter, when present, must equal the caller's own scope. It exists so a
	// mismatch is REFUSED rather than silently rewritten — an adapter that
	// believes it is reporting for another needs to hear that it cannot.
	Adapter string `json:"adapter,omitempty"`
}

// handleActivityReport accepts hops only the adapter can see — notably
// channel.op.completed with real delivery latency, which upgrades an edge from
// "sent, unconfirmed" to confirmed.
//
// Reporting is OPTIONAL. An adapter that reports nothing still appears on the
// graph through manager-side events; it simply never confirms delivery.
