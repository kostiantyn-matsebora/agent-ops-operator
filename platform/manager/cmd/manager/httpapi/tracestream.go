package httpapi

// GET /channel/trace/stream (runtime-trace design D1-D8, channel-adapter
// contract MGR-16/MGR-17). It lives in the main layer, beside the ops
// stream it is modelled on, rather than in internal/foundation: the
// fan-out mechanics (internal/foundation/tracehub.Hub) are generic and
// domain-free, but THIS file is not mechanics — it is the one place that
// already imports both the conversations module's handler (which posts
// through the hub) and the channels module's TraceReach (which scopes a
// subscriber), so wiring them together here keeps every module importing
// only contracts, exactly as layering.md requires. A module's own trigger
// package cannot do this: TraceReach belongs to channels (it reads Channel
// CRs and conversation records the channels module already holds), but the
// stream itself answers a plain HTTP request with no channels-module verb
// of its own to decode into — so, like the ops stream before it, it is
// main-layer composition, not a channels-module trigger.
import (
	"context"
	"net/http"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelsmod "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/tracehub"

	"k8s.io/apimachinery/pkg/types"
)

// eventTrace is the one SSE event this stream carries: a trace event's bytes,
// forwarded verbatim (MGR-16 — the manager never re-shapes it).
const eventTrace = "trace"

// traceStreamPreflight validates and scopes a connection exactly as the ops
// stream's own preflight does (adapterParam, scopeAllows), then resolves the
// ONE further fact design D5/MGR-17 adds: whether adapter's own ChannelAdapter
// CR declares spec.stateAccess.
func (s *Server) traceStreamPreflight(w http.ResponseWriter, r *http.Request) (sub channelsmod.TraceSubscriber, ok bool) {
	adapter, ok := adapterParam(w, r)
	if !ok {
		return channelsmod.TraceSubscriber{}, false
	}
	if !scopeAllows(r, adapter) {
		forbidScope(w)
		return channelsmod.TraceSubscriber{}, false
	}
	if !onlyParams(w, r, queryAdapter) {
		return channelsmod.TraceSubscriber{}, false
	}
	return channelsmod.TraceSubscriber{Adapter: adapter, StateAccess: s.adapterStateAccess(r.Context(), adapter)}, true
}

// adapterStateAccess reports whether adapter's own ChannelAdapter CR sets
// spec.stateAccess. A name that resolves to no CR — an adapter that was
// never registered, or a stale name — answers false: MGR-17's bound-channel
// fallback is what a caller like that falls through to, never full reach.
func (s *Server) adapterStateAccess(ctx context.Context, adapter string) bool {
	var ch agentopsv1alpha1.ChannelAdapter
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: adapter}, &ch); err != nil {
		return false
	}
	return ch.Spec.StateAccess
}

// handleChannelTraceStream is GET /channel/trace/stream: one SSE `trace`
// event per accepted trace event the hub (s.Trace) fans out to this
// subscriber (design D3). Unlike the ops stream, there is nothing to read on
// connect and nothing to replay — a subscriber sees only what is posted
// AFTER it subscribes (design D4's "gaps visible, never repaired" extends to
// the subscription boundary itself: connecting mid-run is itself a gap).
func (s *Server) handleChannelTraceStream(w http.ResponseWriter, r *http.Request) {
	sub, ok := s.traceStreamPreflight(w, r)
	if !ok {
		return
	}
	httptransport.PumpSSE(w, r, s.keepAlive(), streamWriteTimeout, func(ctx context.Context, _ string) (<-chan httptransport.Frame, error) {
		return s.openTraceFeed(ctx, sub), nil
	})
}

// openTraceFeed subscribes to the hub, scoped to sub's own reach, and relays
// every admitted event until ctx ends. s.Trace or s.TraceReach being nil
// degrades to an always-empty stream (tracehub.Hub.Subscribe's own
// nil-safety), never a panic — a Server built for a test or a deployment
// with tracing disabled still serves the route, with nothing on it.
func (s *Server) openTraceFeed(ctx context.Context, sub channelsmod.TraceSubscriber) <-chan httptransport.Frame {
	out := make(chan httptransport.Frame)
	feed := s.Trace.Subscribe(ctx, func(rc context.Context, conversation string) bool {
		if s.TraceReach == nil {
			return sub.StateAccess
		}
		return s.TraceReach.Allows(rc, sub, conversation)
	})
	go func() {
		defer close(out)
		s.relayTrace(ctx, feed, frameSender(ctx, out))
	}()
	return out
}

// relayTrace sends every event the hub delivers until the context ends, the
// hub closes nothing (tracehub never closes a subscriber channel — see its
// own doc comment), or a send fails.
func (s *Server) relayTrace(ctx context.Context, sub <-chan tracehub.Event, send func(httptransport.Frame) bool) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-sub:
			if !send(traceFrame(ev)) {
				return
			}
		}
	}
}

// traceFrame wraps one hub event's already-marshaled bytes in an SSE frame —
// nothing here re-encodes it, so the subscriber reads the runtime's own
// TraceEvent JSON byte for byte (MGR-16).
func traceFrame(ev tracehub.Event) httptransport.Frame {
	return httptransport.Frame{Event: eventTrace, Data: ev.Data}
}
