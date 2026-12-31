// Package httpapi is the manager's HTTP surface:
//
//	GET  /healthz
//	GET  /work?convo=&wait=&pod=   runtime long-poll dispatch
//	POST /work/done                runtime completion report
//	POST /work/context             context-sync sidecar operation report
//	POST /work/trace                a run's live trace batch (runtime-trace design D1-D8)
//
// The manager hosts NO signal transports — alert/webhook ingestion lives in
// signal adapters feeding POST /signal/inbound. That endpoint is also how work
// ORIGINATES: there is no route that names a Pipeline, because a caller
// choosing its own wiring is what the Pipeline model exists to prevent.
//
// plus the channel adapter contract (bearer-token auth, see ADAPTER_TOKEN) —
// a channel is OUTPUT ONLY now (channel-output-only design D-f, contract
// 4.0.0):
//
//	GET  /channel/ops?adapter=&wait=    read the next outbound op, changing nothing (204 on timeout)
//	GET  /channel/ops/stream?adapter=   a receipt adapter's ops pushed over SSE (the console)
//	GET  /channel/trace/stream?adapter= a subscribed adapter's live run trace, scoped to its reach (runtime-trace design D3/D5)
//	POST /channel/ops/{id}/ack          the hand-over: the message is never sent again
//	POST /channel/ops/{id}/done         the report: done, or failed with an error
//	GET  /channel/channels?adapter=     channels served by an adapter (+config)
//	GET  /channel/vocabulary            what may be typed, + its revision
//	GET  /channel/state/{channel}/{key} adapter cursor state (Stores.AdapterState)
//	PUT  /channel/state/{channel}/{key}
//	POST /channel/channels/{name}/status  {"ready","reason"?,"message"?}
//
// Five routes a channel used to carry input on are RETIRED (design D-f): for
// one manager release they answer 410 naming their replacement, then 404 —
// see retiredChannelRoute and RetiredRoutesGraceOver.
//
//	POST /channel/inbound                             -> POST /signal/inbound (kind chat)
//	POST /channel/conversations/{name}/reopen         -> POST /command/conversations/{name}/reopen
//	POST /channel/conversations/{name}/delete         -> POST /command/conversations/{name}/delete
//	POST /channel/conversations/{name}/reset-context  -> POST /command/conversations/{name}/reset-context
//	POST /channel/read                                -> POST /command/conversations/read
//
// plus the state read surface (state.go; design state-store-generic-contract
// D-5/D-6), guarded by stateAuth rather than adapterAuth:
//
//	GET /state/conversations               {"revision","items":[record]}
//	GET /state/conversations/{name}        one record
//	GET /state/conversations/stream?since= SSE: put|delete|bookmark|resync
//	GET /state/signals
//	GET /state/signals/stream?since=
//
// /channel/read is OPTIONAL: an adapter that never calls it stays fully
// conformant and its threads simply carry no watermark. The manager owns the
// write — the adapter reports how far a thread has been seen and issues no
// Kubernetes write of its own.
//
// plus the conversation-commands surface (command.go; design D-a/D-b),
// guarded by commandAuth, its own fourth credential — reach is the
// credential alone, never a channel binding:
//
//	POST /command/conversations/{name}/close          202, accepted
//	POST /command/conversations/{name}/reopen         202, accepted
//	POST /command/conversations/{name}/delete         202, accepted
//	POST /command/conversations/{name}/reset-context  202, accepted
//	POST /command/conversations/read                  200, per-entry outcomes
//
// Every command body carries "actor" (required) and MAY carry
// "conversationId" (refused 409 when stale).
package httpapi

import (
	"context"
	"net/http"
	"sync"
	"time"

	channelsmod "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels"
	conversationsmod "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations"
	runtimesmod "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes"
	signalsmod "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals"

	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	controlplane "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/control-plane"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/httpmux"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/tracehub"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

const errInvalidJSON = "invalid JSON"

// Server carries dependencies for the HTTP surface.
type Server struct {
	// StreamKeepAlive overrides the idle SSE keep-alive interval; zero is the
	// transport default.
	StreamKeepAlive time.Duration

	Client client.Client // cached
	Reader client.Reader // APIReader: strong reads for dispatch state
	// Conversations, Runs and Blobs are the only way this surface reaches a
	// Conversation, its run history or a queued input's payload (state-store
	// design D-2).
	Conversations state.Collection[state.ConversationRecord]
	Runs          state.Appended[state.ConversationRecord, state.Run]
	Blobs         state.Blobs
	// Inputs is the conversations' input queue: what GET /work claims the next
	// run's input from, and what POST /work/done settles. Nil is the legacy-only
	// server: it dispatches from the record's own inputs and nothing else.
	Inputs *inputqueue.Queue
	// Signals is the only way publication stores a Signal.
	Signals state.Expiring[signalsmod.SignalRecord]
	// Icons is the only way GET /state/icons/{ref} reaches a fetched icon's
	// stored bytes (entity-icons design D-11). Nil is usable: every lookup
	// then reports not-found, same as an empty library.
	Icons state.IconLibrary
	// AdapterState is the only way /channel/state and /signal/state read or
	// write an adapter's cursor (design D-4) — keyed by state.AdapterStateKey,
	// never a raw annotation patch.
	AdapterState state.Collection[string]
	// Namespaces is the control/conversations pair (split-conversation-
	// namespace). Every wiring read in this package names Namespaces.Control;
	// status.go's two runtime-pod lists name Namespaces.Conversations.
	Namespaces kernel.Namespaces
	Addr       string

	// Runtime is the bootstrap execution config, the same fallback the
	// reconciler builds pods from. Dispatch needs it to answer ONE question
	// before promising continuity: does this deployment give the runtime
	// anywhere to keep a conversation's context?
	Runtime runtimesmod.Config

	// Channel adapter contract. AdapterToken guards /channel/*; empty
	// disables the surface (503) — the manager reads it from env, never from
	// the Secret API.
	Ops          *channelsmod.OpQueue
	Router       *conversationsmod.Router
	AdapterToken string

	// Transport is the command bus (async-command-bus design D-9) every accept
	// handler durably enqueues onto instead of doing the work inline, and
	// the registered consumer.Pool(s) (cmd/manager) claim from to run
	// their handlers. Required by every handler in accept.go/conversationtasks.go —
	// a zero-valued Server built for a test that does not exercise one of
	// them never dereferences it.
	Transport command.Transport

	// Commands is the command processor the converted routes run their
	// handlers through (command-query-processor-library). It is built lazily
	// on first use (ensureCommands) so the piecemeal test Servers need not
	// wire it. Sync commands run with no transport; async ones bind Transport.
	Commands     *command.Processor
	commandsOnce sync.Once

	// Queries is the query processor the converted read routes run through.
	// Built lazily alongside Commands (ensureCommands).
	Queries *query.Processor

	// ControlPlaneToken guards /control-plane/* (internal/foundation/control-plane). A
	// single flat shared secret, its OWN env var (CONTROL_PLANE_TOKEN) —
	// deliberately isolated from AdapterToken and the coordinator token, so
	// a caller holding one can never reach the other's surface. Empty
	// disables the surface (503), the same unconfigured-is-unauthorized
	// rule AdapterToken follows.
	ControlPlaneToken string

	// StateReadToken guards /state/* (design D-6) for a caller that is not an
	// adapter — today housekeeping alone. Read from STATE_READ_TOKEN by
	// cmd/manager/main.go only, never from a Secret. Empty disables this ONE
	// credential; the master token and a stateAccess-granted adapter token
	// still open the surface.
	StateReadToken string

	// CommandToken guards /command/* (conversation-commands design D-a): the
	// FOURTH credential, its own env var COMMAND_TOKEN, read by
	// cmd/manager/main.go only and never from a Secret. Deliberately
	// isolated from AdapterToken, ControlPlaneToken and StateReadToken — a
	// command caller (an operator application, the console) is bounded by
	// this credential ALONE, never by a channel binding, so it must never
	// collapse into one of the other three. Empty disables the surface
	// (503), the same unconfigured-is-unauthorized rule every other
	// credential here follows.
	CommandToken string

	// Activity is the per-hop telemetry log served by /activity*. A nil log is
	// inert, so every emission site can call it unguarded.
	Activity *activity.Log

	// Version is the manager build reported by GET /status.
	Version string
	// MaxActiveConversations is the conversations-pool runtime-slot ceiling
	// reported by GET /status alongside the slots actually in use
	// (separate-member-slot-pool design D-1/D-6) — an uncaused conversation,
	// CausedBy unset.
	MaxActiveConversations int
	// MaxActiveMembers is the members pool's own, fully independent ceiling —
	// a conversation an `invoke` created, CausedBy set.
	MaxActiveMembers int

	// MaxQueuedConversations bounds the PENDING backlog. An unbounded queue
	// reproduces the capacity complaint one level down — no pods, but unbounded
	// Conversation CRs — so ingest declines to create beyond it. This is the one
	// capacity check that cannot live in the reconciler: the point is not to
	// create the object at all. It is a count, not a scheduling decision, so a
	// stale read at worst admits one over the bound. <=0 means the default.
	MaxQueuedConversations int

	// Cooldowns is the leader's per-source cooldown map the consumer pool
	// shares, read here only to report on it (GET /status, the metrics
	// sample). Nil is usable and reports nothing.
	Cooldowns *signalsmod.CooldownBook

	// StorageBreaker judges whether unreachable context is one conversation's
	// loss or an install-wide outage. SHARED with the reconciler, which feeds
	// it the provisioning edge — a pod that cannot attach its volume is the
	// same incident as a run that cannot reach its context, and two breakers
	// disagreeing about that would surface as a bug report far from either.
	// Nil is usable: one is built lazily so a zero-valued Server works.
	StorageBreaker *conversationsmod.Breaker

	// ReplicaIdentity is this process's own identity, the same string the
	// reconciler's claims carry (durable-chat-ops-broker). Compared against
	// the leader-election Lease's holder to decide whether THIS replica may
	// safely claim a channel op on /channel/ops. Empty disables the check
	// (tests, and any Server built with no leader election behind it at
	// all), so a zero-valued Server keeps answering as it always has.
	ReplicaIdentity string

	// RetiredRoutesGraceOver ends the one-release grace design D-f
	// (channel-output-only) names: while false (the default) the five
	// retired /channel/* routes answer 410 naming their replacement and
	// contractOK still serves wire contract "3" beside "4". Once true — set
	// from cmd/manager/main.go's CHANNEL_V3_GRACE_OVER env var, for the
	// release named in the changelog — the retired routes answer 404 like
	// any unknown route, and "3" is refused with the existing 400 naming
	// "4". A manager-release switch, never a per-request choice.
	RetiredRoutesGraceOver bool

	breakerOnce sync.Once

	// Trace is the live run-trace fan-out GET /channel/trace/stream reads from
	// (runtime-trace design D3). Nil disables the stream: Subscribe on a nil
	// Hub returns a nil channel, so the handler serves an empty stream rather
	// than panicking.
	Trace *tracehub.Hub
	// TraceReach answers, per subscriber, which conversations' trace it may
	// see (design D5, channel-adapter contract MGR-17). Nil denies every
	// non-stateAccess subscriber, the same fail-closed default as every other
	// scope check in this package.
	TraceReach *channelsmod.TraceReach
}

// Handler builds the HTTP mux (shared by Start and tests). The registration
// table lives in routes.go — one row per route, with its auth domain — so
// the action-table test can compare the served surface with
// docs/contracts/actions.md. The mux, the auth wrappers and the leader proxy
// are the foundation's (internal/foundation/httpmux).
func (s *Server) Handler() http.Handler {
	return httpmux.Handler(func(mux *http.ServeMux) {
		for _, rt := range s.routes() {
			s.register(mux, rt)
		}
		// /control-plane/*: its own package, its own dedicated token — see
		// internal/foundation/control-plane's doc comment for why this is not
		// folded into adapterAuth/the coordinator token.
		controlplane.RegisterRoutes(mux, s.ControlPlaneToken, s.Client, s.Reader, s.Namespaces.Control)
	}, s.leaderProxyMiddleware())
}

// NeedLeaderElection: the HTTP surface (webhooks, worker dispatch) must serve
// on every replica immediately — only reconcilers require the lease. Without
// this, Alertmanager webhooks are refused for the leader-election window
// (~30s) after every rollout.
func (s *Server) NeedLeaderElection() bool { return false }

// Start implements manager.Runnable.
func (s *Server) Start(ctx context.Context) error {
	srv := &http.Server{Addr: s.Addr, Handler: s.Handler()} //nolint:gosec // an in-cluster listener whose every route reads its own body; a header deadline here would change the long-poll and SSE contract
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	select {
	case <-ctx.Done():
		// ctx is already done, so the drain needs a context of its own.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx) //nolint:contextcheck,wrapcheck // ctx is done, so the drain runs on its own context; the server's result is Start's result
	case err := <-errCh:
		return err
	}
}
