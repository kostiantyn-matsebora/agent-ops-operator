package httpapi

import (
	"net/http"
	"strings"

	signalstrigger "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/trigger"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	channelstrigger "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/trigger"
	conversationstrigger "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/trigger"
	coordinationtrigger "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/trigger"
	controlplane "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/control-plane"
	wiringcontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
	wiringtrigger "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/trigger"
)

// route is one row of the manager's HTTP surface: the method and pattern
// registered on the mux, the auth domain guarding it, and the handler that
// serves it. Handler() builds the mux from this table, and the action-table
// test compares it with docs/contracts/actions.md — a served route missing
// from that page fails the build (action-processing spec).
type route struct {
	method  string // "" registers the pattern for every method
	pattern string
	auth    string
	handler http.HandlerFunc
}

// RouteInfo is the exported view of one route row: what the action-table
// test reads to compare the served surface with docs/contracts/actions.md.
type RouteInfo struct {
	Method  string
	Pattern string
	Auth    string
}

// routes is the full registration table of the API mux, in registration
// order. The auth column names the wrapper applied in Handler(): a wrapper
// name is one of the Server's own auth methods, "coordinatorToken" means the
// handler checks its per-conversation derived token itself, "none" means
// unauthenticated.
func (s *Server) routes() []route {
	s.ensureCommands()
	coordination := &coordinationtrigger.HTTP{Commands: s.Commands, Queries: s.Queries}
	conversations := &conversationstrigger.HTTP{Commands: s.Commands}
	return []route{
		{"GET", "/healthz", "none", func(w http.ResponseWriter, r *http.Request) {
			httptransport.WriteJSON(w, 200, map[string]any{fieldOK: true})
		}},
		{"GET", "/work", "none", conversations.Work},
		{"POST", "/work/done", "none", httptransport.Sync(s.Commands, conversationstrigger.DecodeWorkDone, conversationstrigger.EncodeWorkDone)},
		{"POST", "/work/trace", "none", httptransport.Sync(s.Commands, conversationstrigger.DecodeTraceBatch, conversationstrigger.EncodeTraceBatch)},
		{"POST", "/work/context", "none", conversations.ContextReport},
		{"GET", "/channel/ops", "adapterAuth", s.handleChannelOps},
		{"GET", "/channel/ops/stream", "adapterAuth", s.handleChannelOpsStream},
		{"GET", "/channel/trace/stream", "adapterAuth", s.handleChannelTraceStream},
		{"POST", "/channel/ops/{id}/ack", "adapterAuth", httptransport.Sync(s.Commands, channelstrigger.DecodeAcknowledge, channelstrigger.EncodeAcknowledged)},
		{"POST", "/channel/ops/{id}/done", "adapterAuth", httptransport.Sync(s.Commands, channelstrigger.DecodeComplete, channelstrigger.EncodeOK[channelscontract.OpCompleted])},
		// RETIRED (design D-f): kept registered, still behind adapterAuth so an
		// unauthenticated caller still sees 401, but every handler now answers
		// 410 (then 404 past RetiredRoutesGraceOver) and performs nothing.
		{"POST", "/channel/inbound", "adapterAuth", s.handleChannelInbound},
		{"POST", "/channel/conversations/{name}/reopen", "adapterAuth", s.handleConversationReopen},
		{"POST", "/channel/conversations/{name}/delete", "adapterAuth", s.handleConversationDelete},
		{"POST", "/channel/conversations/{name}/reset-context", "adapterAuth", s.handleContextReset},
		{"GET", "/channel/channels", "adapterAuth", httptransport.Query(s.Queries, s.decodeChannelList, httptransport.EncodeJSON[[]adapterBoundOut])},
		{"GET", "/channel/vocabulary", "adapterAuth", httptransport.Query(s.Queries, decodeIgnoringParams[VocabularyQuery], s.encodeVocabulary)},
		{"GET", "/channel/state/{channel}/{key}", "adapterAuth", httptransport.Query(s.Queries, s.decodeStateGet, httptransport.EncodeJSON[adapterStateValue])},
		{"PUT", "/channel/state/{channel}/{key}", "adapterAuth", httptransport.Sync(s.Commands, s.decodeStatePut, encodeSyncJSON[okReply])},
		{"POST", "/channel/channels/{name}/status", "adapterAuth", httptransport.Sync(s.Commands, s.decodeChannelStatus, channelstrigger.EncodeOK[channelscontract.ChannelStatusSet])},
		{"POST", "/channel/read", "adapterAuth", s.handleChannelRead}, // RETIRED, see above
		// /command/*: conversation-commands' own surface, the fourth credential
		// (commandAuth). Reach is the credential alone — see command.go.
		{"POST", "/command/conversations/{name}/close", "commandAuth", s.handleCommandClose},
		{"POST", "/command/conversations/{name}/reopen", "commandAuth", s.handleCommandReopen},
		{"POST", "/command/conversations/{name}/delete", "commandAuth", s.handleCommandDelete},
		{"POST", "/command/conversations/{name}/reset-context", "commandAuth", s.handleCommandResetContext},
		{"POST", "/command/conversations/read", "commandAuth", httptransport.Sync(s.Commands, s.decodeCommandRead, encodeSyncJSON[CommandReadResult])},
		{"POST", "/signal/inbound", "signalAuth", httptransport.Sync(s.Commands, signalstrigger.DecodeInbound, signalstrigger.EncodeAccepted)},
		{"GET", "/signal/sources", "signalAuth", httptransport.Query(s.Queries, s.decodeSignalSources, httptransport.EncodeJSON[[]adapterBoundOut])},
		{"GET", "/signal/state/{source}/{key}", "signalAuth", httptransport.Query(s.Queries, s.decodeSignalStateGet, httptransport.EncodeJSON[adapterStateValue])},
		{"PUT", "/signal/state/{source}/{key}", "signalAuth", httptransport.Sync(s.Commands, s.decodeSignalStatePut, encodeSyncJSON[okReply])},
		{"POST", "/signal/sources/{name}/status", "signalAuth", httptransport.Sync(s.Commands, s.decodeSignalStatus, encodeSyncJSON[okReply])},
		// GET /signal/threads (design D-d/D-i, channel-output-only): a signal
		// adapter that carries replies learns a thread's ids without reading any
		// conversation record — signalAuth already refuses a derived channel-
		// adapter token, which never validates against the SignalAdapter list.
		{"GET", "/signal/threads", "signalAuth", httptransport.Query(s.Queries, s.decodeSignalThreads, httptransport.EncodeJSON[threadWire])},
		{"GET", "/state/conversations", "stateAuth", httptransport.Query(s.Queries, decodeNoParams[ConversationsListQuery], httptransport.EncodeJSON[conversationsListResponse])},
		{"GET", "/state/conversations/stream", "stateAuth", s.handleStateConversationsStream},
		{"GET", "/state/conversations/{name}", "stateAuth", httptransport.Query(s.Queries, s.decodeStateConversationGet, httptransport.EncodeJSON[conversationWire])},
		{"GET", "/state/signals", "stateAuth", httptransport.Query(s.Queries, decodeNoParams[SignalsListQuery], httptransport.EncodeJSON[signalsListResponse])},
		{"GET", "/state/signals/stream", "stateAuth", s.handleStateSignalsStream},
		// ?ref=, not a path segment: net/http's ServeMux cleans a request path
		// before matching it against any pattern — including {ref...} — and
		// collapses the "//" a URL reference's own scheme carries, redirecting
		// instead of ever reaching the handler. A query parameter is never
		// path-cleaned.
		{"GET", "/state/icons", "stateAuth", s.handleStateIconGet},
		// async-command-bus task 5.8: read-only, same /state/* token scheme.
		{"GET", "/state/tasks", "stateAuth", httptransport.Query(s.Queries, decodeNoParams[TasksListQuery], httptransport.EncodeJSON[tasksListResponse])},
		{"GET", "/state/tasks/stream", "stateAuth", s.handleStateTasksStream},
		{"GET", "/state/tasks/{id}", "stateAuth", httptransport.Query(s.Queries, s.decodeTaskGet, httptransport.EncodeJSON[taskWire])},
		{"GET", "/state/dead-letters", "stateAuth", httptransport.Query(s.Queries, s.decodeDeadLetters, s.encodeDeadLetters)},
		{"GET", "/activity", "anyAdapterAuth", httptransport.Query(s.Queries, s.decodeActivity, httptransport.EncodeJSON[activityResponse])},
		{"GET", "/activity/stream", "anyAdapterAuth", s.handleActivityStream},
		{"POST", "/activity", "anyAdapterAuth", httptransport.Sync(s.Commands, s.decodeActivityReport, encodeActivityAccepted)},
		{"GET", "/status", "anyAdapterAuth", httptransport.Query(s.Queries, decodeIgnoringParams[StatusQuery], httptransport.EncodeJSON[statusResponse])},
		{"GET", "/pipelines/{name}/resolved", "anyAdapterAuth", httptransport.Query(s.Queries, wiringtrigger.DecodePipelineResolved, httptransport.EncodeJSON[wiringcontract.PipelineResolved])},
		// /coordinate/*: the coordination module's own surface. The coordinator
		// token is checked inside each handler (per-conversation derived), no
		// wrapper here.
		{"POST", "/coordinate/invoke", "coordinatorToken", coordination.Invoke},
		{"POST", "/coordinate/close", "coordinatorToken", coordination.Close},
		{"POST", "/coordinate/escalate", "coordinatorToken", coordination.Escalate},
		{"POST", "/coordinate/read", "coordinatorToken", coordination.Read()},
		{"POST", "/coordinate/agents", "coordinatorToken", coordination.Agents()},
		{"POST", "/coordinate/tree", "coordinatorToken", coordination.Tree()},
		{"POST", "/coordinate/open-roots", "coordinatorToken", coordination.OpenRoots()},
	}
}

// wrap applies the auth wrapper a route row names. A row whose auth is
// checked inside its handler (coordinatorToken) or absent (none) passes
// through unchanged.
func (s *Server) wrap(auth string, h http.HandlerFunc) http.HandlerFunc {
	switch auth {
	case "adapterAuth":
		return s.adapterAuth(h)
	case "signalAuth":
		return s.signalAuth(h)
	case "stateAuth":
		return s.stateAuth(h)
	case "commandAuth":
		return s.commandAuth(h)
	case "anyAdapterAuth":
		return s.anyAdapterAuth(h)
	default:
		return h
	}
}

// register installs one route row on mux.
func (s *Server) register(mux *http.ServeMux, rt route) {
	pattern := rt.pattern
	if rt.method != "" {
		pattern = rt.method + " " + rt.pattern
	}
	mux.HandleFunc(pattern, s.wrap(rt.auth, rt.handler))
}

// RouteTable returns every route this Server serves, including the
// /control-plane/* surface the control-plane package registers. The
// action-table test compares it with docs/contracts/actions.md.
func (s *Server) RouteTable() []RouteInfo {
	rows := s.routes()
	out := make([]RouteInfo, 0, len(rows)+3)
	for _, rt := range rows {
		out = append(out, RouteInfo{Method: rt.method, Pattern: rt.pattern, Auth: rt.auth})
	}
	for _, rt := range controlplane.RouteTable() {
		out = append(out, RouteInfo{Method: rt.Method, Pattern: rt.Pattern, Auth: rt.Auth})
	}
	return out
}

// RegisterCoordinateRoutes wires the /coordinate/* surface onto mux. The
// rows live in routes() beside every other route, so the action-table test
// sees them; this helper registers the subset for a caller building a mux
// by hand.
func (s *Server) RegisterCoordinateRoutes(mux *http.ServeMux) {
	for _, rt := range s.routes() {
		if strings.HasPrefix(rt.pattern, "/coordinate/") {
			s.register(mux, rt)
		}
	}
}
