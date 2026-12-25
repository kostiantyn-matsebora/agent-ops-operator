// Package httpapi is the manager's HTTP surface:
//
//	GET  /healthz
//	GET  /work?convo=&wait=&pod=   runtime long-poll dispatch
//	POST /work/done                runtime completion report
//	POST /work/context             context-sync sidecar operation report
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
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	signalsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain"

	signalstore "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/domain/storagebreaker"
	convhandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler/conversationtask"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	controlplane "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/control-plane"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/httpmux"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/runtimepod"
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
	Signals state.Expiring[signalstore.SignalRecord]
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
	Runtime runtimepod.Config

	// Channel adapter contract. AdapterToken guards /channel/*; empty
	// disables the surface (503) — the manager reads it from env, never from
	// the Secret API.
	Ops          *channelshandler.OpQueue
	Router       *convhandler.Router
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
	// conversationOnce guards the conversation verbs' registration on Commands
	// (ConversationProcessor).
	conversationOnce sync.Once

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
	Cooldowns *signalsdomain.CooldownBook

	// StorageBreaker judges whether unreachable context is one conversation's
	// loss or an install-wide outage. SHARED with the reconciler, which feeds
	// it the provisioning edge — a pod that cannot attach its volume is the
	// same incident as a run that cannot reach its context, and two breakers
	// disagreeing about that would surface as a bug report far from either.
	// Nil is usable: one is built lazily so a zero-valued Server works.
	StorageBreaker *storagebreaker.Breaker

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
}

// defaultMaxQueuedConversations is the pending-backlog bound when unset.
const defaultMaxQueuedConversations = 50

const errAdapterAuthUnset = "adapter auth not configured"

func (s *Server) maxQueued() int {
	if s.MaxQueuedConversations > 0 {
		return s.MaxQueuedConversations
	}
	return defaultMaxQueuedConversations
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

// leaderProxyMiddleware is the ONE place every route becomes a dumb proxy on
// a non-leader (hardcode-manager-replicas, generalized from the single
// /channel/ops exception chat-ops-broker-telegram-gateway shipped first).
//
// Every endpoint here ultimately reads or writes the Kubernetes API, which is
// consistent regardless of which replica answers — so in principle any
// replica could serve any of them correctly. In practice, repeatedly fixing
// ONE more endpoint at a time (first /channel/ops, then /activity*) was
// exactly the whack-a-mole this exists to stop: a replica this request
// happens to land on is an implementation detail no caller should have to
// route around, and the next endpoint nobody thought to check is the one
// that breaks next.
//
// /healthz is the one exemption answering about THIS pod specifically — it
// answers liveness/readiness for THIS pod, and proxying it would report on a
// different pod's health entirely. /state/ joins it (design D-7): a store
// read is backend-consistent, not leader-affine — Get/List/Watch answer the
// same from any replica, so proxying would only drop the console's and
// housekeeping's feeds during a leader rollout for no correctness gain. This
// already covers /state/tasks* and /state/dead-letters (async-command-bus
// task 5.8), since both are registered under the /state/ prefix.
//
// /channel/ops and /channel/ops/{id}/done join them too (async-command-bus
// design D-11): OpQueue is now bus-backed (sections 5/6), not an in-memory
// structure only the leader ever populated, so a claim/poll/complete reads
// or writes the bus consistently from any replica. The leader-only
// restriction that used to keep these two off this list was a property of
// the old in-memory queue, not of the endpoint itself, and is retired along
// with it.
//
// A handler reached despite this (the proxy attempt failed, or none applied)
// falls through to its OWN local behavior unchanged — ordinary,
// replica-safe handling that needed no leader at all.
func (s *Server) leaderProxyMiddleware() httpmux.Middleware {
	return httpmux.LeaderProxy(httpmux.Leader{IsLeader: s.isLeader, Target: s.leaderProxyTarget}, leaderExempt)
}

// leaderExempt names the paths that answer from ANY replica (see
// leaderProxyMiddleware's comment for why each is on the list).
func leaderExempt(path string) bool {
	return path == "/healthz" ||
		path == "/channel/ops" ||
		path == "/channel/ops/stream" ||
		isChannelOpReportPath(path) ||
		strings.HasPrefix(path, "/state/")
}

// isChannelOpReportPath reports whether path is a POST /channel/ops/{id}/ack or
// /done, the other leader-exempt /channel/ops routes (D-11). {id} is an opaque
// bus-assigned identifier, never a further path segment, so a prefix/suffix check
// is exact without needing the mux's own pattern match.
func isChannelOpReportPath(path string) bool {
	const prefix = "/channel/ops/"
	for _, suffix := range []string{"/ack", "/done"} {
		if strings.HasPrefix(path, prefix) && strings.HasSuffix(path, suffix) &&
			len(path) > len(prefix)+len(suffix) {
			return true
		}
	}
	return false
}

// NeedLeaderElection: the HTTP surface (webhooks, worker dispatch) must serve
// on every replica immediately — only reconcilers require the lease. Without
// this, Alertmanager webhooks are refused for the leader-election window
// (~30s) after every rollout.
func (s *Server) NeedLeaderElection() bool { return false }

// Start implements manager.Runnable.
func (s *Server) Start(ctx context.Context) error {
	srv := &http.Server{Addr: s.Addr, Handler: s.Handler()}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

// auth is the foundation's bearer-token wrappers, bound to this Server's
// credentials. The settings are read per request, so a token set after the
// mux is built is the one a request meets.
func (s *Server) auth() httpmux.Auth {
	return httpmux.Auth{
		Settings: func() httpmux.Settings {
			return httpmux.Settings{
				AdapterToken:   s.AdapterToken,
				StateReadToken: s.StateReadToken,
				CommandToken:   s.CommandToken,
				Client:         s.Client,
				Control:        s.Namespaces.Control,
			}
		},
		ChannelToken: channelsdomain.DeriveAdapterToken,
		SignalToken:  channelsdomain.DeriveSignalAdapterToken,
	}
}

// adapterAuth guards /channel/*: the master token has full scope, a derived
// per-adapter token is scoped to that adapter's name.
func (s *Server) adapterAuth(next http.HandlerFunc) http.HandlerFunc {
	return s.auth().Adapter(next)
}

// commandAuth guards /command/* with its own flat credential.
func (s *Server) commandAuth(next http.HandlerFunc) http.HandlerFunc {
	return s.auth().Command(next)
}

// stateAuth guards /state/*: the master token, STATE_READ_TOKEN, or a derived
// adapter token whose CR sets spec.stateAccess.
func (s *Server) stateAuth(next http.HandlerFunc) http.HandlerFunc {
	return s.auth().State(next)
}

// anyAdapterAuth accepts the master token or ANY derived adapter token.
func (s *Server) anyAdapterAuth(next http.HandlerFunc) http.HandlerFunc {
	return s.auth().AnyAdapter(next)
}

// adapterParam reads the contract's adapter selector. The retired `type`
// parameter is refused loudly rather than treated as absent: an outdated
// adapter must fail visibly instead of being served an empty list and looking
// healthy while delivering nothing.
func adapterParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	if name := r.URL.Query().Get(queryAdapter); name != "" {
		return name, true
	}
	if r.URL.Query().Get(queryType) != "" {
		httptransport.WriteJSON(w, 400, map[string]string{fieldError: "the 'type' parameter was renamed to 'adapter' (it names the adapter CR)"})
		return "", false
	}
	httptransport.WriteJSON(w, 400, map[string]string{fieldError: "missing adapter"})
	return "", false
}

// contractOK enforces the outbound message contract handshake on the ops
// long-poll: an adapter declares `contract=<version>` and is refused otherwise.
//
// Without it the failure is silent and baffling. An adapter built against the
// string-valued contract reads `op.text`, finds nothing, and posts empty
// messages forever — healthy-looking, delivering nothing. So the check is at the
// door, and the 400 names the version to build against, exactly as the retired
// `?type=` parameter names its replacement.
//
// channelsdomain.PreviousContractVersion ("3") is also served for one manager release
// (design D-f): s.RetiredRoutesGraceOver false (the default) accepts it
// identically to channelsdomain.ContractVersion; once true, "3" is refused with this
// same 400, naming "4" as the version to build against.
func (s *Server) contractOK(w http.ResponseWriter, r *http.Request) bool {
	got := r.URL.Query().Get(queryContract)
	if got == channelsdomain.ContractVersion {
		return true
	}
	if got == channelsdomain.PreviousContractVersion && !s.RetiredRoutesGraceOver {
		return true
	}
	detail := "this adapter declared no outbound contract version"
	if got != "" {
		detail = fmt.Sprintf("this adapter speaks contract %q", got)
	}
	httptransport.WriteJSON(w, 400, map[string]string{fieldError: fmt.Sprintf(
		"%s; the manager serves %q. Ops carry a TYPED message (op.message{kind,body,…}) and a topic "+
			"descriptor (op.topic{…}), never rendered text — an adapter reading op.text would post empty "+
			"messages. Render the message kinds and request /channel/ops?adapter=…&contract=%s",
		detail, channelsdomain.ContractVersion, channelsdomain.ContractVersion)})
	return false
}

// scopeAllows enforces the per-adapter type scope; master-token requests
// (empty scope) pass everything.
func scopeAllows(r *http.Request, channelType string) bool {
	scope := httpmux.ScopeFrom(r.Context())
	return scope == "" || scope == channelType
}

func forbidScope(w http.ResponseWriter) {
	httptransport.WriteJSON(w, 403, map[string]string{fieldError: "token is scoped to another channel type"})
}

// opReadLimit is how many messages GET /channel/ops lists: the next one. An
// adapter acknowledges it, delivers, reports, and reads again, so a longer list
// would only be offered twice.
const opReadLimit = 1

// ackReply answers an acknowledgement (design D-17).
type ackReply struct {
	OK bool `json:"ok"`
	// DeliveryTTLSeconds is how long the adapter has to report done or failed;
	// with no report by then the manager fails the message and never resends it.
	// Zero for an adapter whose acknowledgement is only its receipt.
	DeliveryTTLSeconds int `json:"deliveryTtlSeconds"`
	// Consumed is true when the manager consumed the message at the
	// acknowledgement and nothing further is to be reported.
	Consumed bool `json:"consumed"`
}

func (s *Server) handleChannelOps(w http.ResponseWriter, r *http.Request) {
	channelType, ok := adapterParam(w, r)
	if !ok {
		return
	}
	if !scopeAllows(r, channelType) {
		forbidScope(w)
		return
	}
	if !s.contractOK(w, r) {
		return
	}
	wait, _ := strconv.Atoi(r.URL.Query().Get(queryWait))
	if wait > 30 {
		wait = 30
	}
	// THE CHANGE RIDES A CONNECTION THE ADAPTER ALREADY HOLDS.
	//
	// The manager cannot dial an adapter — a ChannelAdapter's port is optional
	// and the contract is pull-only — so a vocabulary change reaches an
	// otherwise idle adapter here, on the poll it is already blocked in. A
	// header rather than a body field, because the empty case is a bodyless 204
	// and giving it a body would change what every existing adapter parses.
	//
	// Computed ONCE per request, before the wait: it is a read of the informer
	// cache, and recomputing it every second of a 30-second poll would buy
	// nothing an adapter can act on any sooner. The revision rides EVERY poll
	// response, since the manager cannot dial an otherwise-idle adapter any
	// other way.
	s.setVocabularyRevision(r.Context(), w)

	// async-command-bus design D-11: OpQueue is bus-backed (sections 5/6),
	// not an in-memory structure only the leader ever populated, so ANY
	// replica claims consistently from the same backing store — the old
	// leader-only refusal here (and leaderProxyMiddleware's proxy attempt
	// for this route) is retired along with it. s.Ops.Read below reads the
	// bus directly; no leader check is needed before it.

	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	for {
		// A read changes nothing: an op read here by an adapter that dies before
		// acknowledging is simply offered again.
		if ops := s.Ops.Read(r.Context(), channelType, opReadLimit); len(ops) > 0 {
			httptransport.WriteJSON(w, 200, ops[0])
			return
		}
		if time.Now().After(deadline) {
			w.WriteHeader(204)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// handleChannelOpAck is POST /channel/ops/{id}/ack, the hand-over (design D-17).
// From it the manager never sends the message again. For a receipt adapter it is
// also the consumption; for the rest the delivery TTL it answers starts now, and
// the adapter reports done or failed within it. Idempotent: a repeat answers the
// same reply. 404 when the message is gone (consumed, expired), 409 when it is
// held but not being offered.

// retiredReply is one retired /channel/* route's 410 body (design D-f): the
// reason it no longer does anything, plus the exact replacement route to
// call instead. Table lives on retiredChannelRoute's call sites, not here.
type retiredReply struct {
	Error       string `json:"error"`
	Replacement string `json:"replacement"`
}

// retiredChannelRoute answers one of the five routes channel-output-only
// retired (design D-f): 410 naming reply as long as the one-release grace
// (s.RetiredRoutesGraceOver) holds, 404 — exactly as any route this mux
// never registered — once it is over. adapterAuth wraps every one of these
// in the route table, so an unauthenticated or wrongly-credentialed caller
// is refused 401 before ever reaching here; this handler itself performs
// NOTHING, the one requirement the spec states beside the status code.
func (s *Server) retiredChannelRoute(reply retiredReply) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.RetiredRoutesGraceOver {
			http.NotFound(w, r)
			return
		}
		httptransport.WriteJSON(w, 410, reply)
	}
}

// handleChannelInbound answered a channel's inbound reply (async-command-bus
// design D-9/convhandler.Router.HandleMessage, both removed). A channel is
// output-only now (channel-output-only design D-f): a reply travels as a
// chat signal carrying conversationId, POST /signal/inbound
// (internal/httpapi/replysignal.go), never this route.
func (s *Server) handleChannelInbound(w http.ResponseWriter, r *http.Request) {
	s.retiredChannelRoute(retiredReply{
		Error:       "retired in channel contract 4.0.0: a reply is a chat signal",
		Replacement: "POST /signal/inbound with kind chat",
	})(w, r)
}

// handleConversationReopen answered a channel's reopen verb directly
// (reachConversation's binding check, removed with it). Reopening is a
// conversation command now (conversation-commands design D-a/D-b): the
// command surface's own credential is reach, never a channel binding.
func (s *Server) handleConversationReopen(w http.ResponseWriter, r *http.Request) {
	s.retiredChannelRoute(retiredReply{
		Error:       "retired in channel contract 4.0.0: reopening a conversation is a command",
		Replacement: "POST /command/conversations/{name}/reopen",
	})(w, r)
}

// handleConversationDelete answered a channel's delete verb directly. See
// handleConversationReopen's doc comment — same migration, same surface.
func (s *Server) handleConversationDelete(w http.ResponseWriter, r *http.Request) {
	s.retiredChannelRoute(retiredReply{
		Error:       "retired in channel contract 4.0.0: deleting a conversation is a command",
		Replacement: "POST /command/conversations/{name}/delete",
	})(w, r)
}

// deleteCascadeCommandsForActor lists rootName's own causedBy subtree
// (convhandler.Router.Descendants: current state, any depth) and turns it into one
// DeleteCommand per conversation, DEEPEST-FIRST post-order,
// rootName itself last — task 5.10's exact ordering. Every descendant this
// reaches is already Closed by the time its ancestor is (the close cascade
// closes a whole subtree before any of it can be deleted), so there is no
// "not yet closed" case to refuse here.
//
// Descendants resolves on the ROOT'S ID now (conversation-identity Decision
// 6: causedBy.Parent holds ID, not Name), so the root's own record is read
// FIRST, ahead of the subtree walk rather than after it — a root already
// gone (another racing delete) yields an empty rootID, and Descendants of
// an empty ID is empty by the index's own construction (state.ByCausedBy
// excludes an empty Parent), so the walk degenerates to "just the root's
// own delete" rather than erroring.
//
// actor (the /command/* caller's own attribution, channel-output-only
// design D-c) is stamped onto EVERY command, cascade members
// included — so a command-surface delete's attribution survives into every
// task the cascade enqueues, not only the one naming the caller's own named
// target. handleCommandDelete (command.go) is the one caller now that the
// old /channel/* route calling through with an empty actor is retired.
func (s *Server) deleteCascadeCommandsForActor(ctx context.Context, rootName, actor string) ([]any, error) {
	var rootID string
	if root, _, err := s.Conversations.Get(ctx, state.Key(rootName)); err == nil {
		rootID = root.ID
	}
	descendants, err := s.Router.Descendants(ctx, rootID)
	if err != nil {
		return nil, err
	}
	names := deleteCascadeOrder(rootID, rootName, descendants)
	// A name is reused by a later conversation, and the queue suppresses a
	// repeated command id for its dedup window. The record's ID is new for
	// every life of a name, so a delete of the next conversation under the
	// same name is never swallowed as a repeat of the previous one's
	// (DeleteCommand.IdempotencyKey carries it).
	ids := map[string]string{rootName: rootID}
	for i := range descendants {
		ids[descendants[i].Name] = descendants[i].ID
	}
	cmds := make([]any, 0, len(names))
	for _, name := range names {
		cmds = append(cmds, conversationtask.DeleteCommand{
			Conversation: name, Root: rootName, ConversationID: ids[name], Actor: actor,
		})
	}
	return cmds, nil
}

// deleteCascadeOrder turns a flat descendant list into deepest-first
// post-order, rootName last — a child's own children are visited (and so
// ordered) before it, and rootName is visited only once every other name
// has been. The algorithm itself now lives in conversationtask.CascadeOrder — the
// close cascade (closeCascadeRequests, task 5.3) needs the SAME ordering,
// so it is written once and shared rather than kept as two copies that
// could drift (this function stays, under its own name, only because
// cascade_delete_test.go already pins it).
func deleteCascadeOrder(rootID, rootName string, descendants []state.ConversationRecord) []string {
	return conversationtask.CascadeOrder(rootID, rootName, descendants)
}

func phaseOrOpen(conv *state.ConversationRecord) string {
	if conv.Phase == "" {
		return "open"
	}
	return conv.Phase
}

func (s *Server) stateChannel(r *http.Request, w http.ResponseWriter, name string) *agentopsv1alpha1.Channel {
	var ch agentopsv1alpha1.Channel
	if err := s.Reader.Get(r.Context(), types.NamespacedName{Namespace: s.Namespaces.Control, Name: name}, &ch); err != nil {
		httptransport.WriteJSON(w, 404, map[string]string{fieldError: fmt.Sprintf("unknown channel %q", name)})
		return nil
	}
	if !scopeAllows(r, ch.Spec.Adapter) {
		forbidScope(w)
		return nil
	}
	return &ch
}

// handleStateGet and handleStatePut are the only callers of AdapterState for
// the channel surface (design D-4) — the channel resolves and scopes exactly
// as it always has, and the value moves through Stores.AdapterState instead
// of a raw annotation patch. Under kube that collection IS the same
// agentops.dev/adapter-state-<key> annotation on this same Channel (task
// 3.3), so this is a call-site change, not a wire change.

// getAdapterState reads one adapter cursor, reporting "" for a key never
// written — the same absent-reads-empty rule the old annotation read gave,
// since a value the handler wrote empty is still present (kube/adapterstate_test.go).
func getAdapterState(ctx context.Context, coll state.Collection[string], key state.Key) (string, error) {
	v, _, err := coll.Get(ctx, key)
	if errors.Is(err, state.ErrNotFound) {
		return "", nil
	}
	return v, err
}

// putAdapterState writes v under key: Mutate's get-modify-CAS-retry for a key
// already written, falling back to Create on its first write (Mutate cannot
// get-modify a record that is not there yet) — the same last-write-wins
// outcome the old merge patch gave, now expressed through the contract
// (state-store-generic-contract design D-4, task 3.3's "handlers write
// through Mutate").
func putAdapterState(ctx context.Context, coll state.Collection[string], key state.Key, v string) error {
	_, err := state.Mutate(ctx, coll, key, func(cur *string) error { *cur = v; return nil })
	if !errors.Is(err, state.ErrNotFound) {
		return err
	}
	_, _, err = coll.Create(ctx, key, v)
	if errors.Is(err, state.ErrAlreadyExists) {
		// Lost a race against another writer's first Create: it exists now,
		// so Mutate can get-modify-CAS it.
		_, err = state.Mutate(ctx, coll, key, func(cur *string) error { *cur = v; return nil })
	}
	return err
}
