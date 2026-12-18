// Package httpapi is the manager's HTTP surface:
//
//	GET  /healthz
//	GET  /work?convo=&wait=&pod=&consumer=   input-consumer long-poll dispatch
//	POST /work/done                runtime completion report
//	POST /work/renew               input-consumer lease renewal
//	POST /work/failed              input-consumer failed-attempt report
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
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	controlplane "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/control-plane"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/controller"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convtask"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/dispatch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/ingest"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namespace"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/storagebreaker"
)

const errInvalidJSON = "invalid JSON"

// Server carries dependencies for the HTTP surface.
type Server struct {
	Client client.Client // cached
	Reader client.Reader // APIReader: strong reads for dispatch state
	// Conversations, Runs and Blobs are the only way this surface reaches a
	// Conversation, its run history or a queued input's payload (state-store
	// design D-2).
	Conversations state.Collection[state.ConversationRecord]
	Runs          state.Appended[state.ConversationRecord, state.Run]
	Blobs         state.Blobs
	// Signals is the only way publication stores a Signal.
	Signals state.Expiring[state.SignalRecord]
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
	Namespaces namespace.Namespaces
	Addr       string

	// Runtime is the bootstrap execution config, the same fallback the
	// reconciler builds pods from. Dispatch needs it to answer ONE question
	// before promising continuity: does this deployment give the runtime
	// anywhere to keep a conversation's context?
	Runtime runtimepod.Config

	// Channel adapter contract. AdapterToken guards /channel/*; empty
	// disables the surface (503) — the manager reads it from env, never from
	// the Secret API.
	Ops          *chat.OpQueue
	Router       *chat.Router
	AdapterToken string

	// Bus is the command bus (async-command-bus design D-9) every accept
	// handler durably enqueues onto instead of doing the work inline, and
	// the registered consumer.Pool(s) (cmd/manager) claim from to run
	// HandleConvTask. Required by every handler in accept.go/convtasks.go —
	// a zero-valued Server built for a test that does not exercise one of
	// them never dereferences it.
	Bus commandbus.Bus

	// ControlPlaneToken guards /control-plane/* (internal/control-plane). A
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
	Cooldowns *ingest.CooldownBook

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

const (
	errAdapterAuthUnset = "adapter auth not configured"
	bearerPrefix        = "Bearer "
)

func (s *Server) maxQueued() int {
	if s.MaxQueuedConversations > 0 {
		return s.MaxQueuedConversations
	}
	return defaultMaxQueuedConversations
}

// Handler builds the HTTP mux (shared by Start and tests).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("GET /work", s.handleWork)
	mux.HandleFunc("POST /work/done", s.handleWorkDone)
	mux.HandleFunc("POST /work/renew", s.handleWorkRenew)
	mux.HandleFunc("POST /work/failed", s.handleWorkFailed)
	mux.HandleFunc("POST /work/context", s.handleContextReport)
	mux.HandleFunc("GET /channel/ops", s.adapterAuth(s.handleChannelOps))
	mux.HandleFunc("GET /channel/ops/stream", s.adapterAuth(s.handleChannelOpsStream))
	mux.HandleFunc("POST /channel/ops/{id}/ack", s.adapterAuth(s.handleChannelOpAck))
	mux.HandleFunc("POST /channel/ops/{id}/done", s.adapterAuth(s.handleChannelOpDone))
	// RETIRED (design D-f): kept registered, still behind adapterAuth so an
	// unauthenticated caller still sees 401, but every handler now answers
	// 410 (then 404 past RetiredRoutesGraceOver) and performs nothing.
	mux.HandleFunc("POST /channel/inbound", s.adapterAuth(s.handleChannelInbound))
	mux.HandleFunc("POST /channel/conversations/{name}/reopen", s.adapterAuth(s.handleConversationReopen))
	mux.HandleFunc("POST /channel/conversations/{name}/delete", s.adapterAuth(s.handleConversationDelete))
	mux.HandleFunc("POST /channel/conversations/{name}/reset-context", s.adapterAuth(s.handleContextReset))
	mux.HandleFunc("GET /channel/channels", s.adapterAuth(s.handleChannelList))
	mux.HandleFunc("GET /channel/vocabulary", s.adapterAuth(s.handleVocabulary))
	mux.HandleFunc("GET /channel/state/{channel}/{key}", s.adapterAuth(s.handleStateGet))
	mux.HandleFunc("PUT /channel/state/{channel}/{key}", s.adapterAuth(s.handleStatePut))
	mux.HandleFunc("POST /channel/channels/{name}/status", s.adapterAuth(s.handleChannelStatus))
	mux.HandleFunc("POST /channel/read", s.adapterAuth(s.handleChannelRead)) // RETIRED, see above
	// /command/*: conversation-commands' own surface, the fourth credential
	// (commandAuth). Reach is the credential alone — see command.go.
	mux.HandleFunc("POST /command/conversations/{name}/close", s.commandAuth(s.handleCommandClose))
	mux.HandleFunc("POST /command/conversations/{name}/reopen", s.commandAuth(s.handleCommandReopen))
	mux.HandleFunc("POST /command/conversations/{name}/delete", s.commandAuth(s.handleCommandDelete))
	mux.HandleFunc("POST /command/conversations/{name}/reset-context", s.commandAuth(s.handleCommandResetContext))
	mux.HandleFunc("POST /command/conversations/read", s.commandAuth(s.handleCommandRead))
	mux.HandleFunc("POST /signal/inbound", s.signalAuth(s.handleSignalInbound))
	mux.HandleFunc("GET /signal/sources", s.signalAuth(s.handleSignalSources))
	mux.HandleFunc("GET /signal/state/{source}/{key}", s.signalAuth(s.handleSignalStateGet))
	mux.HandleFunc("PUT /signal/state/{source}/{key}", s.signalAuth(s.handleSignalStatePut))
	mux.HandleFunc("POST /signal/sources/{name}/status", s.signalAuth(s.handleSignalStatus))
	// GET /signal/threads (design D-d/D-i, channel-output-only): a signal
	// adapter that carries replies learns a thread's ids without reading any
	// conversation record — signalAuth already refuses a derived channel-
	// adapter token, which never validates against the SignalAdapter list.
	mux.HandleFunc("GET /signal/threads", s.signalAuth(s.handleSignalThreads))
	mux.HandleFunc("GET /state/conversations", s.stateAuth(s.handleStateConversationsList))
	mux.HandleFunc("GET /state/conversations/stream", s.stateAuth(s.handleStateConversationsStream))
	mux.HandleFunc("GET /state/conversations/{name}", s.stateAuth(s.handleStateConversationGet))
	mux.HandleFunc("GET /state/signals", s.stateAuth(s.handleStateSignalsList))
	mux.HandleFunc("GET /state/signals/stream", s.stateAuth(s.handleStateSignalsStream))
	// ?ref=, not a path segment: net/http's ServeMux cleans a request path
	// before matching it against any pattern — including {ref...} — and
	// collapses the "//" a URL reference's own scheme carries, redirecting
	// instead of ever reaching the handler. A query parameter is never
	// path-cleaned.
	mux.HandleFunc("GET /state/icons", s.stateAuth(s.handleStateIconGet))
	// async-command-bus task 5.8: read-only, same /state/* token scheme.
	mux.HandleFunc("GET /state/tasks", s.stateAuth(s.handleStateTasksList))
	mux.HandleFunc("GET /state/tasks/stream", s.stateAuth(s.handleStateTasksStream))
	mux.HandleFunc("GET /state/tasks/{id}", s.stateAuth(s.handleStateTaskGet))
	mux.HandleFunc("GET /state/dead-letters", s.stateAuth(s.handleStateDeadLetters))
	mux.HandleFunc("GET /activity", s.anyAdapterAuth(s.handleActivity))
	mux.HandleFunc("GET /activity/stream", s.anyAdapterAuth(s.handleActivityStream))
	mux.HandleFunc("POST /activity", s.anyAdapterAuth(s.handleActivityReport))
	mux.HandleFunc("GET /status", s.anyAdapterAuth(s.handleStatus))
	mux.HandleFunc("GET /pipelines/{name}/resolved", s.anyAdapterAuth(s.handlePipelineResolved))
	s.RegisterCoordinateRoutes(mux)
	// /control-plane/*: its own package, its own dedicated token — see
	// internal/control-plane's doc comment for why this is not folded into
	// adapterAuth/the coordinator token.
	controlplane.RegisterRoutes(mux, s.ControlPlaneToken, s.Client, s.Reader, s.Namespaces.Control)
	return s.leaderProxyMiddleware(mux)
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
func (s *Server) leaderProxyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" ||
			r.URL.Path == "/channel/ops" ||
			r.URL.Path == "/channel/ops/stream" ||
			isChannelOpReportPath(r.URL.Path) ||
			strings.HasPrefix(r.URL.Path, "/state/") ||
			s.isLeader(r.Context()) {
			next.ServeHTTP(w, r)
			return
		}
		// The proxy reads the body to forward it, and a failed attempt leaves
		// nothing to read. A request that falls through to the local handler
		// must still carry its body, or a POST reaches its handler empty and
		// is refused as the caller's mistake while the real cause was a leader
		// mid-rollout. Bodies on this surface are small JSON, so hold a copy.
		held, restore := holdBody(r)
		if s.proxyToLeader(w, r) {
			return
		}
		restore(held)
		next.ServeHTTP(w, r)
	})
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

// maxHeldBody bounds the copy kept for a fall-through. A body past it cannot
// be replayed, and is forwarded as it comes.
const maxHeldBody = 1 << 20

// noRestore is the restore function for a body that was not held.
func noRestore([]byte) {
	// Nothing was held, so there is nothing to put back.
}

// holdBody reads r's body into memory so it can be forwarded and, if the
// forward fails, handed to the local handler. It returns the bytes and a
// function that restores them onto r. A request with no body, or one too large
// to hold, is left alone.
func holdBody(r *http.Request) ([]byte, func([]byte)) {
	if r.Body == nil || r.Body == http.NoBody {
		return nil, noRestore
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxHeldBody+1))
	if err != nil || len(data) > maxHeldBody {
		// Put back what was read ahead of the rest, so the stream is whole.
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(data), r.Body), r.Body}
		return nil, noRestore
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	return data, func(b []byte) { r.Body = io.NopCloser(bytes.NewReader(b)) }
}

// anyAdapterAuth accepts the master token or ANY derived adapter token, channel
// or signal. The introspection surfaces are cross-cutting — the console holds
// both identities and reads them with whichever it has — so scoping them to one
// adapter kind would only force a caller to pick a token arbitrarily.
func (s *Server) anyAdapterAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.AdapterToken == "" {
			writeJSON(w, 503, map[string]string{"error": errAdapterAuthUnset})
			return
		}
		got := strings.TrimPrefix(r.Header.Get("Authorization"), bearerPrefix)
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.AdapterToken)) == 1 {
			next(w, r)
			return
		}
		var channels agentopsv1alpha1.ChannelAdapterList
		if err := s.Client.List(r.Context(), &channels, client.InNamespace(s.Namespaces.Control)); err == nil {
			for i := range channels.Items {
				want := chat.DeriveAdapterToken(s.AdapterToken, channels.Items[i].Name)
				if subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1 {
					next(w, r.WithContext(context.WithValue(r.Context(), adapterScopeKey{}, channels.Items[i].Name)))
					return
				}
			}
		}
		var signals agentopsv1alpha1.SignalAdapterList
		if err := s.Client.List(r.Context(), &signals, client.InNamespace(s.Namespaces.Control)); err == nil {
			for i := range signals.Items {
				want := chat.DeriveSignalAdapterToken(s.AdapterToken, signals.Items[i].Name)
				if subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1 {
					next(w, r.WithContext(context.WithValue(r.Context(), adapterScopeKey{}, signals.Items[i].Name)))
					return
				}
			}
		}
		writeJSON(w, 401, map[string]string{"error": "unauthorized"})
	}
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

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

// ---- work dispatch ----------------------------------------------------------

func (s *Server) resolvePayload(ctx context.Context) dispatch.PayloadResolver {
	return func(item state.InputItem) (string, error) {
		if item.PayloadRef == "" {
			return item.Payload, nil
		}
		blob, err := s.Blobs.Get(ctx, item.PayloadRef)
		if err != nil {
			return "", err
		}
		return blob.Payload, nil
	}
}

// workAsk is one GET /work request, parsed.
type workAsk struct {
	convo string
	// pod is the runtime pod's name, recorded as the conversation's RuntimePod.
	pod string
	// consumer is the identity that holds the claim this ask makes. The
	// input-consumer sends its pod's name, so a restarted one is the same
	// consumer and is handed its own held unit back.
	consumer string
	wait     int
}

// workResponse is GET /work's 200 body: the unit, plus the bus-wide lease the
// caller derives its renewal cadence from. The embedded unit's fields stay at
// the top level, exactly where a runtime has always read them.
type workResponse struct {
	dispatch.WorkUnit
	LeaseMs int64 `json:"leaseMs"`
}

func (s *Server) handleWork(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ask := workAsk{convo: q.Get("convo"), pod: q.Get("pod"), consumer: q.Get("consumer")}
	ask.wait, _ = strconv.Atoi(q.Get("wait"))
	if ask.wait > 30 {
		ask.wait = 30
	}
	if ask.convo == "" {
		writeJSON(w, 400, map[string]string{"error": "missing convo"})
		return
	}
	// A runtime that still polls for itself sends no consumer. It is refused by
	// name before anything is claimed, so it can never run an input a second
	// input-consumer in the same pod also runs (design D12).
	if ask.consumer == "" {
		writeJSON(w, 400, map[string]string{"error": errConsumerRequired})
		return
	}
	if len(ask.consumer) > maxConsumerLen {
		writeJSON(w, 400, map[string]string{"error": "consumer too long"})
		return
	}
	lease, ok := s.leaseDuration()
	if !ok {
		writeJSON(w, 500, map[string]string{"error": fmt.Sprintf("command bus %T does not report its lease", s.Bus)})
		return
	}
	// The long poll is now the queue's own claim wait (design
	// conversation-inputs-on-convoy-queues, D3): a new input reaches an idle
	// pod as soon as it is published, rather than up to 2s later on the old
	// record-poll loop, and a second poll while one run is inflight blocks on
	// the claim itself — the convoy queue's one-message-per-key guarantee —
	// instead of this handler re-checking Inflight every tick.
	//
	// The wait budget bounds ONLY the queue claim inside tryDispatch (built
	// there, around ClaimKey alone) — never this ambient ctx. Wrapping it
	// here too, even at wait=0, poisons every ordinary read tryDispatch does
	// first (the conversation/profile/tooling/context lookups): an
	// already-expired context.WithTimeout(ctx, 0) fails the very first
	// context-aware Get with DeadlineExceeded, which this handler's own error
	// branch below reads as "204, nothing to serve" even though a claimable
	// input was sitting right there — every one of those lookups must run on
	// the caller's real context, unbounded by wait, exactly as the old
	// record-poll loop's single wait=0 pass did.
	unit, served, err := s.tryDispatch(r.Context(), ask)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			w.WriteHeader(204)
			return
		}
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if !served {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, 200, workResponse{WorkUnit: unit, LeaseMs: lease.Milliseconds()})
}

// effectiveTooling resolves the wiring's half of the conversation's tool
// access from the MCPToolsets it bound, together with the mode that composes it
// with the agent definition's own tools in the runtime. The profile contributes
// nothing — capabilities live only on the Pipeline. A ref that no longer
// resolves fails the dispatch and is recorded on the conversation, never
// degraded to partial tooling.
func (s *Server) effectiveTooling(ctx context.Context, conv *state.ConversationRecord) (dispatch.Tooling, error) {
	byRef, err := s.resolveToolsets(ctx, conv, conv.Toolsets)
	if err != nil {
		return dispatch.Tooling{}, err
	}
	return dispatch.Tooling{
		AllowedTools: dispatch.EffectiveAllowedTools(byRef),
		Mode:         dispatch.ToolsModeOfRecord(conv.Toolsets),
	}, nil
}

// resolveToolsets reads a binding's MCPToolsets in ref order.
func (s *Server) resolveToolsets(ctx context.Context, conv *state.ConversationRecord,
	binding *state.ToolsetBinding) ([][]string, error) {

	if binding == nil {
		return nil, nil
	}
	byRef := make([][]string, 0, len(binding.Refs))
	for _, ref := range binding.Refs {
		var ts agentopsv1alpha1.MCPToolset
		if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: ref}, &ts); err != nil {
			err = fmt.Errorf("bound MCPToolset %q: %w", ref, err)
			s.setToolingCondition(ctx, conv, "ToolsetUnresolved", err.Error())
			return nil, err
		}
		byRef = append(byRef, ts.Spec.Tools)
	}
	return byRef, nil
}

// setToolingCondition surfaces a binding failure on the conversation so it is
// visible in `kubectl describe` rather than only in manager logs.
func (s *Server) setToolingCondition(ctx context.Context, conv *state.ConversationRecord, reason, message string) {
	_ = state.Patch(ctx, s.Conversations, conv, func(r *state.ConversationRecord) {
		r.SetCondition(state.Condition{
			Type: controller.ConditionToolingResolved, Status: state.ConditionFalse,
			Reason: reason, Message: message,
		})
	})
}

// conversationByID resolves /work's convo= strictly by the runtime's own
// CONVO_ID (conversation-identity Decision 1/7), never by the display Name a
// reused name could share with an unrelated, later conversation. The runtime
// pod is handed its CONVO_ID once, at creation (podspec.go), and echoes it
// back on every poll for the rest of its life — a Name-keyed lookup here
// would let a pod outlive its own Conversation's deletion and recreation
// under the same name, and start polling a stranger's work queue.
//
// List has no revision, so this is Get's own compare-and-swap lookup done in
// two steps: resolve the id to the record's current Name, then Get that Name
// for the Revision the caller's own Update below is conditioned on.
func (s *Server) conversationByID(ctx context.Context, id string) (state.ConversationRecord, state.Revision, error) {
	matches, err := s.Conversations.List(ctx, state.ByID, id)
	if err != nil {
		return state.ConversationRecord{}, "", err
	}
	if len(matches) == 0 {
		return state.ConversationRecord{}, "", fmt.Errorf("conversation id %q: %w", id, state.ErrNotFound)
	}
	return s.Conversations.Get(ctx, state.Key(matches[0].Name))
}

// anyChatChannel reports whether at least one named Channel resolves to an
// adapter. A dangling ref counts as chat-less.
func (s *Server) anyChatChannel(ctx context.Context, refs []string) bool {
	for _, ref := range refs {
		var ch agentopsv1alpha1.Channel
		if err := s.Client.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: ref}, &ch); err == nil && ch.Spec.Adapter != "" {
			return true
		}
	}
	return false
}

func (s *Server) tryDispatch(ctx context.Context, ask workAsk) (dispatch.WorkUnit, bool, error) {
	conv, rev, err := s.conversationByID(ctx, ask.convo)
	if err != nil {
		return dispatch.WorkUnit{}, false, err
	}
	if s.dispatchBlocked(ctx, &conv) {
		return dispatch.WorkUnit{}, false, nil
	}
	in, err := s.dispatchInputs(ctx, &conv)
	if err != nil {
		return dispatch.WorkUnit{}, false, err
	}
	// A consumer asking again while its own claim is held and live is handed
	// that same unit, never a second claim (design D6/D12): its process
	// restarted, or its answer was lost on the way. Judged before the hold
	// below, since the unit was claimed before any hold began.
	ic := dispatch.ItemContext{Conv: &conv, Profile: &in.profile, Tools: in.tools, ContextID: in.contextID}
	if unit, held, heldErr := s.heldUnit(ctx, ic, ask.consumer); heldErr != nil || held {
		return unit, held, heldErr
	}
	if in.hold {
		return dispatch.WorkUnit{}, false, nil
	}
	return s.claimAndDispatch(ctx, ask, claimDispatchParams{
		conv: &conv, rev: rev, profile: &in.profile, tools: in.tools, contextID: in.contextID,
		podName: ask.pod, consumer: ask.consumer,
	})
}

// dispatchInputs is what a dispatch reads before it may claim: the profile,
// the tooling the wiring grants, and the context handle, or the instruction to
// hold without claiming.
type dispatchInputs struct {
	profile   agentopsv1alpha1.AgentProfile
	tools     dispatch.Tooling
	contextID string
	hold      bool
}

func (s *Server) dispatchInputs(ctx context.Context, conv *state.ConversationRecord) (dispatchInputs, error) {
	var in dispatchInputs
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: conv.ProfileRef}, &in.profile); err != nil {
		return dispatchInputs{}, fmt.Errorf("read profile %q of %q: %w", conv.ProfileRef, conv.Name, err)
	}
	var err error
	if in.tools, err = s.effectiveTooling(ctx, conv); err != nil {
		return dispatchInputs{}, err
	}
	in.contextID, in.hold, err = s.contextForDispatch(ctx, conv)
	return in, err
}

// claimAndDispatch claims the conversation's next input and records it as the
// run now inflight.
func (s *Server) claimAndDispatch(ctx context.Context, ask workAsk, p claimDispatchParams) (dispatch.WorkUnit, bool, error) {
	// The queue's own claim is the long poll (design D3): bounded by its own
	// claimCtx, built from wait here rather than inherited from ctx above —
	// every ordinary read before this point (conversationByID, the profile,
	// tooling, ResolveFor) must run on the caller's real context, unbounded
	// by the dispatch wait, or a wait=0 poll (an already-expired claimCtx)
	// would fail the FIRST of those reads instead of reaching the claim at
	// all. wait=0 cancels immediately: ClaimKey still tries once, non-
	// blockingly, before its own select observes the cancellation (the old
	// record-poll loop's single wait=0 pass, D3). A claim that finds nothing
	// within claimCtx returns context.DeadlineExceeded/Canceled, which
	// handleWork reads as "not served" rather than an error. While a run is
	// already inflight for this key, the convoy queue's one-message-per-key
	// guarantee alone blocks the claim — nothing here needs to recheck
	// conv.Inflight.
	claimer, ok := s.Bus.(commandbus.KeyClaimer)
	if !ok {
		return dispatch.WorkUnit{}, false, fmt.Errorf("work dispatch: command bus %T does not support a key-scoped claim", s.Bus)
	}
	claimCtx, claimCancel := context.WithTimeout(ctx, time.Duration(ask.wait)*time.Second)
	defer claimCancel()
	task, err := claimer.ClaimKey(claimCtx, convinput.Queue, commandbus.Key(p.conv.Name), ask.consumer)
	if err != nil {
		return dispatch.WorkUnit{}, false, err
	}
	unit, ok, err := s.dispatchClaimedInput(ctx, p, task)
	if err != nil {
		return dispatch.WorkUnit{}, false, s.failClaimOnDispatchError(ctx, task, err)
	}
	return unit, ok, nil
}

// claimDispatchParams bundles what dispatchClaimedInput needs to resolve and
// record one claimed input, beyond the claim (task) itself — a parameter
// object in place of a sixth-and-seventh positional argument (revive
// argument-limit; go.md's "long parameter list" remedy).
type claimDispatchParams struct {
	conv      *state.ConversationRecord
	rev       state.Revision
	profile   *agentopsv1alpha1.AgentProfile
	tools     dispatch.Tooling
	contextID string
	podName   string
	consumer  string
}

// dispatchBlocked reports the two admission gates that make tryDispatch
// serve nothing, without ever claiming:
//
//   - A closed conversation is inert: it serves no work. A pod still polling
//     after /close landed, with an input queued before it, would otherwise
//     be handed that input, and a dispatch would write Working over Closed.
//     Closed is sticky until an explicit reopen, so the conversation never
//     reads Closed again and its pod runs on until its idle timeout (the
//     TestReplicasTwoDeliversEveryConsoleThread failure on manager-v0.65.0).
//   - The pending-topic gate: a channel-bound conversation waits until AT
//     LEAST ONE thread binding exists before its first unit dispatches
//     (waiting for all would deadlock on one broken channel; late topics
//     catch up). Dangling channelRefs stay chat-less. Delivery itself needs
//     no channel lookup — the operator routes every result to the bound
//     channels after /work/done.
func (s *Server) dispatchBlocked(ctx context.Context, conv *state.ConversationRecord) bool {
	if conv.Phase == state.PhaseClosed {
		return true
	}
	return len(conv.Threads) == 0 && s.anyChatChannel(ctx, conv.ChannelRefs)
}

// contextForDispatch resolves the context handle a claimed input dispatches
// with, and whether tryDispatch must hold instead of claiming at all.
//
// Continuity is PROMISED ONLY WHERE IT IS POSSIBLE. A runtime that keeps
// context on its context volume, in a deployment providing none, can never
// continue anything — the pod exits on its idle timeout and takes the context
// with it. Withholding the handle makes that conversation single-run by
// declaration: it answers each message fresh and says so, instead of failing
// every follow-up for a configuration the operator deliberately chose.
//
// While contexts are unreachable across the install, dispatching a
// continuation only reproduces the failure and spends the message. hold=true
// means: hold WITHOUT claiming (design conversation-inputs-on-convoy-queues,
// D5/D1) — the input stays on the queue, untouched, and goes out with its
// context once the store answers again. A conversation with nothing to
// continue is unaffected. The pod-crash-mid-run case (internal/controller)
// is the one that claims first and then must call Bus.Fail with a delay —
// here nothing has been claimed yet, so there is nothing to fail.
func (s *Server) contextForDispatch(ctx context.Context, conv *state.ConversationRecord) (contextID string, hold bool, err error) {
	resolved, err := runtimepod.ResolveFor(ctx, s.Reader, s.Conversations, s.Namespaces.Control, conv, s.Runtime)
	if err != nil {
		return "", false, err
	}
	if resolved.ContinuityPossible() {
		contextID = conv.ContextID()
	}
	if contextID != "" {
		if open, _ := s.breaker().Open(); open {
			return "", true, nil
		}
	}
	return contextID, false, nil
}

// failClaimOnDispatchError fails task with a short-backoff retry (the
// queue's own declared policy, Attempts: 0 so it never dead-letters) rather
// than holding the claim for the whole 70-minute ack wait — a lost
// optimistic-concurrency race is routine and retryable, never surfaced to
// the pod as a 500. Returns nil when dispatchErr was a benign,
// already-retried conflict, so the caller reports "not served" rather than
// an error.
func (s *Server) failClaimOnDispatchError(ctx context.Context, task commandbus.Task, dispatchErr error) error {
	code := commandbus.CodeInternal
	if errors.Is(dispatchErr, state.ErrConflict) {
		code = commandbus.CodeConflict
	}
	failErr := s.Bus.Fail(ctx, task.UID, task.Lease.Token, code, dispatchErr.Error())
	if code == commandbus.CodeConflict && failErr == nil {
		return nil
	}
	if failErr != nil {
		return fmt.Errorf("dispatch claimed input: %w (and fail the claim: %w)", dispatchErr, failErr)
	}
	return dispatchErr
}

// dispatchClaimedInput finishes a claim ClaimKey already returned: decode its
// payload, resolve the single work unit (dispatch.NextForItem, design D7 —
// "one input, one run", a convoy queue has no second claim left to batch
// against), and record the new Inflight by the task's own uid and lease
// token (design D4) with a compare-and-swap on rev. A lost race is failed
// with a short backoff rather than left to the ack wait's full 70 minutes —
// the claim already exists, the record write is what needs to catch up.
func (s *Server) dispatchClaimedInput(ctx context.Context, p claimDispatchParams, task commandbus.Task) (dispatch.WorkUnit, bool, error) {
	payload, err := convinput.Decode(task.Payload)
	if err != nil {
		return dispatch.WorkUnit{}, false, fmt.Errorf("decode claimed input %s: %w", task.UID, err)
	}
	ic := dispatch.ItemContext{Conv: p.conv, Profile: p.profile, Tools: p.tools, ContextID: p.contextID}
	unit, err := dispatch.NextForItem(ic, s.resolvePayload(ctx), time.Now(), payload.Item)
	if err != nil {
		return dispatch.WorkUnit{}, false, fmt.Errorf("resolve work unit for claimed input %s: %w", task.UID, err)
	}
	now := time.Now().UTC()
	p.conv.Inflight = &state.InflightRun{
		RunID: unit.RunID, DispatchedAt: now,
		TaskUID: task.UID, LeaseToken: task.Lease.Token, Consumer: p.consumer,
	}
	// The kube backend drops LeaseToken on write (state/kube/mapping.go): it is
	// the bus's credential and a Conversation's status is readable. Later reports
	// resolve it from the bus (convinput.HeldLease).
	p.conv.Phase = state.PhaseWorking
	p.conv.LastActivity = &now
	if p.podName != "" {
		p.conv.RuntimePod = p.podName
	}
	if _, err := s.Conversations.Update(ctx, state.Key(p.conv.Name), p.rev, *p.conv); err != nil {
		if errors.Is(err, state.ErrConflict) {
			return dispatch.WorkUnit{}, false, fmt.Errorf("record claimed input %s: %w", task.UID, err)
		}
		return dispatch.WorkUnit{}, false, err
	}
	pipeline := s.pipelineName(ctx, p.conv)
	s.Activity.Emit(activity.Event{
		Kind:     activity.KindRunDispatched,
		From:     s.originNode(pipeline, p.conv.Name),
		To:       activity.Node(activity.NodeRuntime, s.runtimeName(ctx, p.conv)),
		Pipeline: pipeline, Conversation: p.conv.Name, RunID: unit.RunID,
		Detail: "1 input to " + p.profile.Name,
	})
	return unit, true, nil
}

// pipelineName attributes a conversation to its originating pipeline, or "" when
// the wiring is ambiguous. INFERRED from materialized bindings — a Conversation
// records no pipelineRef — so a blank answer is the honest one and never a
// guess. Telemetry labelling only; nothing routes on it.
func (s *Server) pipelineName(ctx context.Context, conv *state.ConversationRecord) string {
	if p := chat.PipelineForConversation(ctx, s.Client, s.Namespaces.Control, conv); p != nil {
		return p.Name
	}
	return ""
}

// originNode names the graph node a conversation's work flows from: its
// pipeline when attribution succeeded, the conversation itself when it did not.
// Falling back to the conversation keeps the hop renderable without inventing an
// edge from a pipeline that may not be the one that ran it.
func (s *Server) originNode(pipeline, conversation string) *activity.NodeRef {
	if pipeline != "" {
		return activity.Node(activity.NodePipeline, pipeline)
	}
	return activity.Node(activity.NodeConversation, conversation)
}

// runtimeName names the AgentRuntime a CONVERSATION executes on, for telemetry
// attribution. It follows the pod builder's own chain — the conversation's
// snapshot, then the deprecated profile ref, then "default" — because a graph
// edge naming a different runtime than the pod ran on is worse than no edge.
func (s *Server) runtimeName(ctx context.Context, conv *state.ConversationRecord) string {
	if conv != nil && conv.RuntimeRef != "" {
		return conv.RuntimeRef
	}
	if conv != nil && conv.ProfileRef != "" {
		var profile agentopsv1alpha1.AgentProfile
		if err := s.Client.Get(ctx, types.NamespacedName{
			Namespace: s.Namespaces.Control, Name: conv.ProfileRef}, &profile); err == nil {
			if profile.Spec.RuntimeRef != nil && profile.Spec.RuntimeRef.Name != "" {
				return profile.Spec.RuntimeRef.Name // DEPRECATED, one release
			}
		}
	}
	return s.defaultRuntimeName(ctx)
}

// pipelineRuntimeName answers what a capability would run on, for the resolved
// endpoint the console reads before any conversation exists. Same chain, minus
// the snapshot there is nothing to snapshot from yet.
func (s *Server) pipelineRuntimeName(ctx context.Context, capability agentopsv1alpha1.AgentCapabilitySpec,
	profile *agentopsv1alpha1.AgentProfile) string {

	if capability.RuntimeRef != nil && capability.RuntimeRef.Name != "" {
		return capability.RuntimeRef.Name
	}
	if profile != nil && profile.Spec.RuntimeRef != nil && profile.Spec.RuntimeRef.Name != "" {
		return profile.Spec.RuntimeRef.Name // DEPRECATED, one release
	}
	return s.defaultRuntimeName(ctx)
}

func (s *Server) defaultRuntimeName(ctx context.Context) string {
	var rt agentopsv1alpha1.AgentRuntime
	if err := s.Client.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: "default"}, &rt); err == nil {
		return rt.Name
	}
	return "default"
}

type workDone struct {
	// Convo is the Conversation this report is for.
	Convo string `json:"convo"`
	// Consumer is the input-consumer that held the run, the same identity it
	// claimed and renewed under. Optional: a report without one is checked
	// against the run id alone (a caller that is not an input-consumer).
	Consumer string `json:"consumer,omitempty"`
	// RunID is the unit's own id, round-tripped.
	RunID string `json:"runId"`
	// Status is "succeeded" or "failed". The manager treats any other
	// value as a failed run.
	Status string `json:"status"`
	// ExitCode is the process exit code, when the runtime has one to
	// report.
	ExitCode *int32 `json:"exitCode,omitempty"`
	// RuntimeContextID is the handle for the context this run leaves behind —
	// the one to continue next time. Runtimes may report it on a FAILED run too:
	// a crash after the context was established should not strand it.
	RuntimeContextID string `json:"runtimeContextId,omitempty"`
	// SessionID is the retired spelling, accepted for one release so an older
	// runtime image keeps working. DEPRECATED.
	SessionID string `json:"sessionId,omitempty"`
	// Continuity says what happened to the context this run was asked to
	// continue: "continued", "new", or "unavailable" (a new one was needed
	// because the named context could not be reached).
	//
	// The manager cannot infer this. It sends a handle and receives a
	// handle, and when they differ it has no way to tell an agent that
	// branched deliberately from one that was forced to start over. The
	// runtime knows, because it is the component that tried.
	//
	// ABSENT MEANS NO CLAIM: a runtime that does not implement it keeps today's
	// behaviour, because an addition to the contract must not make an existing
	// runtime look broken.
	Continuity string `json:"continuity,omitempty"`
	// ContinuityReason is free text from the runtime explaining why a context
	// could not be continued. Recorded VERBATIM — the manager does not know
	// where any given runtime keeps its context, so any explanation it invented
	// would be confident and sometimes wrong.
	ContinuityReason string `json:"continuityReason,omitempty"`
	// Result is the run's answer. Truncated to 2000 bytes by the manager,
	// never refused for length.
	Result string `json:"result,omitempty"`
	// Brief is what the runtime extracted as this conversation's one- or
	// two-sentence description (design D-I) — a contract field, never a
	// parsed section of `result`. LATEST-WINS, the same rule as
	// `runtimeContextId`: absent leaves the stored one untouched.
	Brief string `json:"brief,omitempty"`
	// Turns is one entry per model call this run made, bounded in count and
	// field size (workreport.go). It becomes one activity hop and nothing
	// else — telemetry, never written to the Conversation.
	Turns []Turn `json:"turns,omitempty"`
	// ToolCalls is one entry per tool call this run made, bounded in count
	// and field size (workreport.go). It becomes one activity hop and
	// nothing else — telemetry, never written to the Conversation.
	ToolCalls []ToolCall `json:"toolCalls,omitempty"`
}

// Continuity report values. Runtime-agnostic by construction: they describe what
// happened to a CONTEXT, naming no session, no flag and no storage medium.
const (
	// ContinuityContinued: the run continued the context it was given.
	ContinuityContinued = "continued"
	// ContinuityNew: the run started a new context, having been given none.
	ContinuityNew = "new"
	// ContinuityUnavailable: the run was given a handle and could not reach the
	// context it named. This is the one that means context was LOST.
	ContinuityUnavailable = "unavailable"
)

func (s *Server) handleWorkDone(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var d workDone
	if err := json.Unmarshal(body, &d); err != nil {
		writeJSON(w, 400, map[string]string{"error": errInvalidJSON})
		return
	}
	if err := validateReport(&d); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	ctx := r.Context()
	// d.Convo is the runtime's own CONVO_ID, echoed back verbatim from the
	// value GET /work handed it — resolved the same way, by ID, never by a
	// Name a deleted-and-recreated conversation could share with the one
	// this report is actually for (conversation-identity Decision 1/7).
	conv, _, err := s.conversationByID(ctx, d.Convo)
	if err != nil {
		code := 500
		if errors.Is(err, state.ErrNotFound) {
			code = 404
		}
		writeJSON(w, code, map[string]string{"error": err.Error()})
		return
	}
	key := state.Key(conv.Name)
	// A report for a claim this caller no longer holds is refused BEFORE
	// anything is recorded: the input was returned to the queue when the lease
	// lapsed, and it runs again, so recording this report as well would run the
	// input twice. A repeat of a report already recorded is the one exception:
	// the consumer's retry of a done whose answer was lost must still read 200.
	alreadyRecorded, err := s.runRecorded(ctx, key, d.RunID)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if !alreadyRecorded {
		if reason, message := unheldReport(&conv, &d); reason != "" {
			refuseWorkClaim(w, reason, message)
			return
		}
	}
	now := time.Now().UTC()
	// An unavailable context during an OUTAGE holds its work instead of losing
	// it: the input stays pending so it can be dispatched once contexts are
	// reachable again, with the context it was always meant to continue.
	// Consuming it here would spend the message on a failure the infrastructure
	// caused.
	hold := false
	if d.Continuity == ContinuityUnavailable {
		hold = s.breaker().Report()
	}
	// What this run consumed and when it started, read off the inflight entry
	// BEFORE it is cleared below — the only place this run's true start time is
	// ever recorded. A coordinator's member is created mid-run, well before the
	// run that invoked it writes its own entry; the console anchors the member's
	// transcript position to this run's window (item #15 QA) and needs a real
	// StartedAt for it, not the finish time standing in for both ends.
	//
	// The messages this run consumed are recorded WITH the run: the record must
	// exist before the reconciler is allowed to prune the queue entry, or a
	// crash between the two would lose what a person said, silently.
	var (
		recorded  []state.RecordedInput
		startedAt *time.Time
		latencyMs int64
		turn      turnEvidence
	)
	// The move stamp (design D-A) is consumed with the rest of the inflight
	// entry — read here, judged below, surviving nowhere else.
	if inf := conv.Inflight; inf != nil && inf.RunID == d.RunID {
		latencyMs = now.Sub(inf.DispatchedAt).Milliseconds()
		started := inf.DispatchedAt
		startedAt = &started
		if !hold {
			recorded = s.recordInputsFromTask(ctx, inf.TaskUID)
		}
		turn = turnEvidence{Dispatched: !hold && d.Continuity != ContinuityUnavailable, Moved: inf.Moved}
		// Settle (or, held, fail with a delay so the bus redelivers once the
		// context recovers) the claim by its own task uid and lease token
		// (design D4/D9) — the only two things a report arriving on another
		// replica needs. ErrLeaseLost on a run already recorded is a benign
		// duplicate: a RACING duplicate can reach this same claim before the
		// clear below lands, and the bus itself tells the two apart. On a run
		// not yet recorded it is a claim that lapsed after the check above, and
		// is refused the same way.
		var settleErr error
		if hold {
			settleErr = s.holdClaimForRedelivery(ctx, inf)
		} else {
			settleErr = s.settleClaim(ctx, inf)
		}
		switch {
		case settleErr == nil, alreadyRecorded && errors.Is(settleErr, commandbus.ErrLeaseLost):
		case errors.Is(settleErr, commandbus.ErrLeaseLost):
			refuseWorkClaim(w, reasonLeaseLost, "the claim on "+conv.Name+" lapsed or was taken")
			return
		default:
			writeJSON(w, 500, map[string]string{"error": settleErr.Error()})
			return
		}
	}
	result := d.Result
	if len(result) > maxRecordedResult {
		result = result[:maxRecordedResult]
	}
	run := state.Run{
		RunID: d.RunID, Status: d.Status, ExitCode: d.ExitCode, Result: result,
		StartedAt: startedAt, FinishedAt: &now,
		// This manager owes the reply to every bound thread. Recorded on the run
		// itself so the obligation survives the process that took it on.
		DeliveryTracked: true,
		// The questions, beside the answer. Without them a conversation records
		// half a thread: durable results linked by inputIds to text the queue
		// already deleted.
		Inputs: recorded,
	}
	// A Coordinator root's turn is judged BEFORE the run is recorded and its
	// inflight entry cleared (design D-B, moveperturn.go). That order is what
	// makes the hand-back durable: a manager that stops between the append and
	// the record below leaves the inflight entry in place, so the runtime's
	// retried report is judged again and the append, idempotent per run, lands
	// once. The corrective input is pending, so the phase lands Queued. A run
	// that reaches maxTurns is not judged: the root closes on that edge, and a
	// hand-back into a thread about to close helps nobody.
	missed := false
	if !turnsReachMax(&conv) && s.Router != nil {
		missed = s.actOnMiss(ctx, &conv, d.RunID, result, judgeRootTurn(&conv, d.Status, turn, recorded))
	}
	if err := s.recordRun(ctx, key, run); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	var (
		maxTurnsExceeded bool
		desiredPhase     = state.PhaseIdle
	)
	reported := d.RuntimeContextID
	if reported == "" {
		reported = d.SessionID // the retired spelling, accepted for one release
	}
	if d.Continuity == ContinuityContinued {
		s.breaker().Continued()
	}
	updated, err := state.Mutate(ctx, s.Conversations, key, func(c *state.ConversationRecord) error {
		// No more ProcessedInputIDs bookkeeping (design D4/D9): settle above
		// is this run's dedup now, and the bus's own command id dedup is what
		// a resubmit of the same input checks, never a bounded list here.
		if c.Inflight != nil && c.Inflight.RunID == d.RunID {
			c.Inflight = nil
		}
		applyReport(c, &d, reported, hold)
		// Turns count on the conversation WHOSE OWN status this is, when ITS OWN
		// run is recorded — never when a member's result arrives as an input, so N
		// members finishing at once is one turn (design D-C, D-E). Absent Budget
		// means this conversation is not itself a Coordinator's root: nothing to
		// count.
		maxTurnsExceeded = false
		if b := c.Budget; b != nil {
			b.Turns++
			maxTurnsExceeded = b.MaxTurns > 0 && b.Turns >= b.MaxTurns
		}
		// Phase now reads the queue, not conv.Inputs (design D5): Queued when
		// anything still waits on the bus for this key, or a run was missed
		// back onto it, else Idle.
		pendingNow, perr := convinput.Pending(ctx, s.Bus, c.Name)
		if perr != nil {
			return fmt.Errorf("check pending inputs for %s: %w", c.Name, perr)
		}
		desiredPhase = state.PhaseIdle
		if missed || pendingNow {
			desiredPhase = state.PhaseQueued
		}
		c.LastActivity = &now
		return nil
	})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	conv = updated
	// Phase moves in its OWN write, never folded into the one above: a run that
	// was still in flight when /close landed reports its completion here, and
	// this write must not un-close the conversation when that belated report
	// lands — Closed is sticky until an explicit reopen. Folded in, a write
	// landing after close's own silently reverted phase to Idle/Queued while
	// leaving ClosedAt stamped — measured live on the chart-v14.0.0 release
	// smoke (TestConsoleLifecycle/close_then_delete).
	if err := s.setPhaseUnlessClosed(ctx, conv.Name, desiredPhase); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	pipeline := s.pipelineName(ctx, &conv)
	s.emitRunCalls(ctx, &conv, pipeline, d.RunID, &d)
	runEvent := activity.Event{
		Kind:     activity.KindRunCompleted,
		From:     activity.Node(activity.NodeRuntime, s.runtimeName(ctx, &conv)),
		To:       s.originNode(pipeline, conv.Name),
		Pipeline: pipeline, Conversation: conv.Name, RunID: d.RunID,
		LatencyMs: latencyMs, Detail: d.Status,
	}
	if d.Status != "succeeded" {
		runEvent.Status = activity.StatusError
	}
	if d.ExitCode != nil {
		runEvent.Detail = fmt.Sprintf("%s (exit %d)", d.Status, *d.ExitCode)
	}
	s.Activity.Emit(runEvent)
	// The operator delivers: agent output goes to EVERY bound thread, through
	// the serving adapters. This is the only delivery path — agents never post
	// to a transport themselves, so no runtime holds channel credentials and
	// no surface can mistake silence for success.
	//
	// This is the FAST PATH, not the only one: the reply's op id is stable per
	// conversation x channel x run and delivery is marked on the run, so a manager
	// restart in the window between this write and an adapter claiming the op
	// re-derives the answer from reconciliation instead of losing it. The message
	// is composed from the RECORDED run so both paths say the same thing.
	if len(conv.ChannelRefs) > 0 && s.Router != nil {
		s.Router.FanOutThread(ctx, &conv)
	}
	// A member's result becomes an input on its PARENT, one hop
	// (coordination-loop) — the FAST PATH; a conversation with no causedBy has
	// nothing to route. The reconciler backstop re-derives a missed append from
	// `causedBy and !RoutedToParent`.
	if conv.CausedBy != nil && s.Router != nil {
		// Keyed on conv.ID, not conv.Name (conversation-identity Decision 6):
		// a member deleted and recreated under the same name while its
		// parent is still open must never have its first run's result
		// skipped as a dup of its predecessor's.
		dedup := "member:" + conv.ID + ":" + d.RunID
		if err := s.Router.AppendMemberResult(ctx, conv.CausedBy, conv.ID, conv.Name, dedup, result); err != nil {
			log.FromContext(ctx).Info("routing member result to parent (backstop will retry)",
				"conversation", conv.Name, "parentId", conv.CausedBy.Parent, "error", err.Error())
		} else if err := s.Runs.Grow(ctx, key, d.RunID, state.Run{RoutedToParent: true}); err != nil &&
			!errors.Is(err, state.ErrNotFound) {
			log.FromContext(ctx).Info("marking run routed to parent (backstop will retry)",
				"conversation", conv.Name, "runId", d.RunID, "error", err.Error())
		}
	}
	// Budget edges are evaluated PER COORDINATOR LEVEL (design D-E): only a
	// conversation that is itself a Coordinator's root carries a Budget, and
	// only ITS OWN maxTurns bounds ITS OWN turns.
	//
	// async-command-bus task 5.4: this call lands AFTER s.recordRun above —
	// confirmed, not just assumed, by reading the lines between them — so
	// enqueuing it as a "conv" task here (when s.Bus is set) never races the
	// run being recorded; a retried /work/done redelivery re-enters this
	// same block, recordRun's own de-duplication already makes THAT
	// idempotent, and the close task is submitted under a CommandID stable
	// per conversation, so a redelivery resubmits the SAME suppressed id
	// rather than a second one.
	if maxTurnsExceeded {
		digest := fmt.Sprintf("budget-exceeded: maxTurns (%d) reached", conv.Budget.MaxTurns)
		if err := s.escalateBudgetExceeded(ctx, &conv, digest); err != nil {
			log.FromContext(ctx).Info("escalating on maxTurns",
				"conversation", conv.Name, "error", err.Error())
		}
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// maxRecordedResult bounds the result kept on a run; a longer one is cut, never
// refused.
const maxRecordedResult = 2000

// turnsReachMax reports whether recording one more turn reaches the root's
// maxTurns, judged on the record read before the write.
func turnsReachMax(c *state.ConversationRecord) bool {
	b := c.Budget
	return b != nil && b.MaxTurns > 0 && b.Turns+1 >= b.MaxTurns
}

// recordRun appends the run unless the history already holds it: a retried
// report whose first attempt landed the run but not the inflight clear must not
// record it twice.
func (s *Server) recordRun(ctx context.Context, key state.Key, run state.Run) error {
	recorded, err := s.runRecorded(ctx, key, run.RunID)
	if err != nil || recorded {
		return err
	}
	return s.Runs.Append(ctx, key, run)
}

// runRecorded reports whether the history already holds the run.
func (s *Server) runRecorded(ctx context.Context, key state.Key, runID string) (bool, error) {
	runs, err := s.Runs.List(ctx, key)
	if err != nil {
		return false, err
	}
	for i := range runs {
		if runs[i].RunID == runID {
			return true, nil
		}
	}
	return false, nil
}

// unheldReport judges a report not yet recorded against the claim the
// conversation holds, returning the 409 reason and message when the caller is
// not its holder, or "" when it is. Only a report naming its consumer is held
// to the claim: it is an input-consumer's, whose input is redelivered once the
// claim lapses. A report without one keeps the older, looser reading (a stray
// run id is accepted and judged as no dispatched run).
func unheldReport(conv *state.ConversationRecord, d *workDone) (reason, message string) {
	if d.Consumer == "" {
		return "", ""
	}
	inf := conv.Inflight
	switch {
	case inf == nil:
		return reasonLeaseLost, conv.Name + " holds no run"
	case inf.RunID != d.RunID:
		return reasonWrongRun, "the run held on " + conv.Name + " is not " + d.RunID
	case inf.Consumer != d.Consumer:
		return reasonWrongConsumer, "the run held on " + conv.Name + " belongs to another consumer"
	}
	return "", ""
}

// applyReport records what a work report says about the context onto the
// conversation: the handle, the brief and the continuity condition.
func applyReport(c *state.ConversationRecord, d *workDone, reported string, hold bool) {
	// LATEST-WINS, and recorded on a FAILED run too.
	//
	// This was write-once, which was unsound: a run may legitimately end in a
	// different context than it was asked to continue, and keeping the first
	// handle then named something that no longer existed. Because dispatch and
	// ingest both key off it, every later message repeated the same failed
	// continuation — one recoverable loss became permanent. Recording on failure
	// matters for the same reason: a crash after the context was established
	// otherwise strands it, and the next message starts over.
	if reported != "" {
		c.SetContextID(reported)
	}
	// LATEST-WINS, same rule as the context handle: the agent restates what the
	// conversation is about having read the whole context, so a report omitting
	// it leaves the stored one untouched rather than blanking it.
	if d.Brief != "" {
		brief := d.Brief
		if len(brief) > agentopsv1alpha1.MaxBrief {
			brief = brief[:agentopsv1alpha1.MaxBrief]
		}
		c.Brief = brief
	}
	// Context continuity, recorded where anyone can see it. This is the one
	// failure that leaves a conversation looking entirely healthy — same phase,
	// same run history, answers still arriving — while every answer is given
	// without memory. Every other health fact about a conversation is a
	// condition, so this is one too.
	//
	// ABSENT report = no claim: a runtime that does not implement it leaves the
	// condition untouched rather than appearing to have lost something.
	switch d.Continuity {
	case ContinuityUnavailable:
		reason := d.ContinuityReason
		if reason == "" {
			reason = "the runtime could not reach the context it was given"
		}
		condReason := "ContextUnavailable"
		if hold {
			// Not this conversation's loss: contexts are unreachable across the
			// install, so the work waits rather than being written off.
			condReason = "ContextStoreUnavailable"
			reason = "held: contexts are unreachable across this install, so this " +
				"message waits rather than being answered without its history — " + reason
		}
		c.SetCondition(state.Condition{
			Type: controller.ConditionContextContinuity, Status: state.ConditionFalse,
			Reason: condReason, Message: reason,
		})
	case ContinuityContinued:
		c.SetCondition(state.Condition{
			Type: controller.ConditionContextContinuity, Status: state.ConditionTrue,
			Reason: "Continued", Message: "the run continued this conversation's context",
		})
	}
}

// setPhaseUnlessClosed moves a conversation to Queued or Idle after a run
// completes, UNLESS a concurrent /close already moved it to Closed — Closed
// is sticky until an explicit reopen, so a work report that was merely slow
// to arrive must never resurrect the phase close already retired.
//
// Phase is the one field here that must be re-decided against the LATEST state
// rather than the state this request started with, so the decision is made
// inside the compare-and-swap loop and a loser re-reads.
func (s *Server) setPhaseUnlessClosed(ctx context.Context, name string, desired string) error {
	_, err := state.Mutate(ctx, s.Conversations, state.Key(name), func(c *state.ConversationRecord) error {
		if c.Phase != state.PhaseClosed {
			c.Phase = desired
		}
		return nil
	})
	if err = state.IgnoreNotFound(err); err != nil {
		return fmt.Errorf("setting phase on %q: %w", name, err)
	}
	return nil
}

// recordInputsFromTask renders the one input a run consumed as the record
// kept on that run (design conversation-inputs-on-convoy-queues, D1/D4): the
// claimed bus task IS the record of what was dispatched now, read back by its
// own uid rather than scanned off conv.Inputs — which a submit no longer
// appends to.
//
// Reads the out-of-line payload where there is one, so the record holds the
// MESSAGE rather than a reference to an object that is about to be pruned.
// The inline cap lives on the record type, applied once, in InputItem.Record.
//
// A task that no longer reads back (already settled, or the uid is empty —
// an inflight entry from before this change) is skipped rather than recorded
// empty: a run whose claim cannot be found this way leaves no questions
// beside its answer, which is strictly less than today, never a crash.
func (s *Server) recordInputsFromTask(ctx context.Context, taskUID string) []state.RecordedInput {
	if taskUID == "" || s.Bus == nil {
		return nil
	}
	task, err := s.Bus.GetTask(ctx, taskUID)
	if err != nil {
		log.FromContext(ctx).Error(err, "reading claimed input for /work/done", "taskUid", taskUID)
		return nil
	}
	payload, err := convinput.Decode(task.Payload)
	if err != nil {
		log.FromContext(ctx).Error(err, "decoding claimed input for /work/done", "taskUid", taskUID)
		return nil
	}
	item := payload.Item
	text, labels := item.Payload, map[string]string(nil)
	if item.PayloadRef != "" {
		if blob, err := s.Blobs.Get(ctx, item.PayloadRef); err == nil {
			text, labels = blob.Payload, blob.Labels
		}
	}
	return []state.RecordedInput{item.Record(text, labels)}
}

// settleClaim settles the bus claim inf carries, by its own task uid and
// lease token (design D4/D6): the ack wait (70 minutes) already outlives a
// run, so this is what actually frees the key for the NEXT input rather than
// leaving a successful run's claim to lapse on its own. holdClaimForRedelivery
// below is the other outcome, for a context-unavailable report.
//
// ErrLeaseLost means another report (a genuine at-least-once duplicate, or a
// racing retry that reached this claim first) already settled or failed it —
// judged exactly as a duplicate completion already is everywhere else in this
// handler, never surfaced as an error.
func (s *Server) settleClaim(ctx context.Context, inf *state.InflightRun) error {
	if s.Bus == nil || inf == nil || inf.TaskUID == "" {
		return nil
	}
	token, err := convinput.HeldLease(ctx, s.Bus, inf)
	if err != nil {
		return fmt.Errorf("settle claim %s: %w", inf.TaskUID, err)
	}
	if err := s.Bus.Settle(ctx, inf.TaskUID, token); err != nil {
		return fmt.Errorf("settle claim %s: %w", inf.TaskUID, err)
	}
	return nil
}

// holdClaimForRedelivery is settleClaim's other outcome, split out rather than
// a bool parameter picking between them (go.md: no flag arguments, two
// behaviours are two functions). Fails the claim with CodeUnavailable, the
// queue's own declared backoff, so the input redelivers once the context
// recovers rather than immediately.
func (s *Server) holdClaimForRedelivery(ctx context.Context, inf *state.InflightRun) error {
	if s.Bus == nil || inf == nil || inf.TaskUID == "" {
		return nil
	}
	token, err := convinput.HeldLease(ctx, s.Bus, inf)
	if err != nil {
		return fmt.Errorf("hold claim %s: %w", inf.TaskUID, err)
	}
	err = s.Bus.Fail(ctx, inf.TaskUID, token, commandbus.CodeUnavailable,
		"context storage unreachable, holding for redelivery")
	if err != nil {
		return fmt.Errorf("hold claim %s: %w", inf.TaskUID, err)
	}
	return nil
}

// ---- channel adapter contract ----------------------------------------------

// adapterScopeKey carries the authenticated adapter's scope — its CR name,
// which IS the type key Channels/SignalSources select — through the request
// context ("" = master token, full scope).
type adapterScopeKey struct{}

// adapterAuth guards /channel/* (constant-time): the master token (ADAPTER_TOKEN
// env) has full scope; a per-adapter token — HMAC-derived from the master key
// and the ChannelAdapter name, validated by re-derivation against the adapter
// list (stateless, survives restarts, zero Secret reads) — is scoped to that
// adapter's name.
func (s *Server) adapterAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.AdapterToken == "" {
			writeJSON(w, 503, map[string]string{"error": errAdapterAuthUnset})
			return
		}
		got := strings.TrimPrefix(r.Header.Get("Authorization"), bearerPrefix)
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.AdapterToken)) == 1 {
			next(w, r)
			return
		}
		var adapters agentopsv1alpha1.ChannelAdapterList
		if err := s.Client.List(r.Context(), &adapters, client.InNamespace(s.Namespaces.Control)); err == nil {
			for i := range adapters.Items {
				want := chat.DeriveAdapterToken(s.AdapterToken, adapters.Items[i].Name)
				if subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1 {
					ctx := context.WithValue(r.Context(), adapterScopeKey{}, adapters.Items[i].Name)
					next(w, r.WithContext(ctx))
					return
				}
			}
		}
		writeJSON(w, 401, map[string]string{"error": "unauthorized"})
	}
}

// ---- command surface auth ---------------------------------------------------

const errCommandAuthUnset = "command auth not configured"

// commandAuth guards /command/* (constant-time): ONE flat shared secret,
// CommandToken/COMMAND_TOKEN — distinct from AdapterToken, ControlPlaneToken
// and StateReadToken (conversation-commands design D-a), so a caller holding
// any of the other three reaches nothing here, and this one reaches nothing
// of theirs. Unlike adapterAuth there is no per-adapter derivation: reach is
// stated by the credential alone, the WHOLE install (design D-b) — a command
// caller is an operator application, not a channel with a binding to prove.
func (s *Server) commandAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.CommandToken == "" {
			writeJSON(w, 503, map[string]string{"error": errCommandAuthUnset})
			return
		}
		got := strings.TrimPrefix(r.Header.Get("Authorization"), bearerPrefix)
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.CommandToken)) == 1 {
			next(w, r)
			return
		}
		writeJSON(w, 401, map[string]string{"error": "unauthorized"})
	}
}

// ---- state read surface auth ------------------------------------------------

// stateAuth guards /state/* (design D-6, constant-time): the master token
// (full reach, same as adapterAuth's), STATE_READ_TOKEN (a non-adapter
// reader — housekeeping, scoped to this surface alone), or a derived
// ChannelAdapter/SignalAdapter token whose CR sets spec.stateAccess. It is
// deliberately NOT adapterAuth with an extra check bolted on: adapterAuth's
// master-token/derived-token halves grant every adapter the SAME reach,
// while here an adapter's own derived token must additionally be GRANTED by
// its CR, so the two cannot be folded into one without the grant becoming
// implicit everywhere adapterAuth is reused.
//
// 401 (token does not derive from anything) vs 403 (it derives, but the CR
// does not declare stateAccess) is the distinction design D-6 draws: a
// caller presenting an adapter's real identity is told exactly what field to
// set, where a caller presenting nothing recognisable is told nothing about
// what exists.
func (s *Server) stateAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.AdapterToken == "" {
			writeJSON(w, 503, map[string]string{"error": errAdapterAuthUnset})
			return
		}
		got := strings.TrimPrefix(r.Header.Get("Authorization"), bearerPrefix)
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.AdapterToken)) == 1 {
			next(w, r)
			return
		}
		if s.StateReadToken != "" && subtle.ConstantTimeCompare([]byte(got), []byte(s.StateReadToken)) == 1 {
			next(w, r)
			return
		}
		name, granted, found := s.stateAdapterFor(r.Context(), got)
		if !found {
			writeJSON(w, 401, map[string]string{"error": "unauthorized"})
			return
		}
		if !granted {
			writeJSON(w, 403, map[string]string{"error": fmt.Sprintf(
				"adapter %q does not declare spec.stateAccess", name)})
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), adapterScopeKey{}, name)))
	}
}

// stateAdapterFor finds the ChannelAdapter or SignalAdapter whose derived
// token is got. found is false when none derives it, granted reports whether
// that CR declares spec.stateAccess.
func (s *Server) stateAdapterFor(ctx context.Context, got string) (name string, granted, found bool) {
	var channels agentopsv1alpha1.ChannelAdapterList
	if err := s.Client.List(ctx, &channels, client.InNamespace(s.Namespaces.Control)); err == nil {
		for i := range channels.Items {
			a := &channels.Items[i]
			if subtle.ConstantTimeCompare([]byte(got), []byte(chat.DeriveAdapterToken(s.AdapterToken, a.Name))) == 1 {
				return a.Name, a.Spec.StateAccess, true
			}
		}
	}
	var sources agentopsv1alpha1.SignalAdapterList
	if err := s.Client.List(ctx, &sources, client.InNamespace(s.Namespaces.Control)); err == nil {
		for i := range sources.Items {
			a := &sources.Items[i]
			if subtle.ConstantTimeCompare([]byte(got), []byte(chat.DeriveSignalAdapterToken(s.AdapterToken, a.Name))) == 1 {
				return a.Name, a.Spec.StateAccess, true
			}
		}
	}
	return "", false, false
}

// adapterParam reads the contract's adapter selector. The retired `type`
// parameter is refused loudly rather than treated as absent: an outdated
// adapter must fail visibly instead of being served an empty list and looking
// healthy while delivering nothing.
func adapterParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	if name := r.URL.Query().Get("adapter"); name != "" {
		return name, true
	}
	if r.URL.Query().Get("type") != "" {
		writeJSON(w, 400, map[string]string{"error": "the 'type' parameter was renamed to 'adapter' (it names the adapter CR)"})
		return "", false
	}
	writeJSON(w, 400, map[string]string{"error": "missing adapter"})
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
// chat.PreviousContractVersion ("3") is also served for one manager release
// (design D-f): s.RetiredRoutesGraceOver false (the default) accepts it
// identically to chat.ContractVersion; once true, "3" is refused with this
// same 400, naming "4" as the version to build against.
func (s *Server) contractOK(w http.ResponseWriter, r *http.Request) bool {
	got := r.URL.Query().Get("contract")
	if got == chat.ContractVersion {
		return true
	}
	if got == chat.PreviousContractVersion && !s.RetiredRoutesGraceOver {
		return true
	}
	detail := "this adapter declared no outbound contract version"
	if got != "" {
		detail = fmt.Sprintf("this adapter speaks contract %q", got)
	}
	writeJSON(w, 400, map[string]string{"error": fmt.Sprintf(
		"%s; the manager serves %q. Ops carry a TYPED message (op.message{kind,body,…}) and a topic "+
			"descriptor (op.topic{…}), never rendered text — an adapter reading op.text would post empty "+
			"messages. Render the message kinds and request /channel/ops?adapter=…&contract=%s",
		detail, chat.ContractVersion, chat.ContractVersion)})
	return false
}

// scopeAllows enforces the per-adapter type scope; master-token requests
// (empty scope) pass everything.
func scopeAllows(r *http.Request, channelType string) bool {
	scope, _ := r.Context().Value(adapterScopeKey{}).(string)
	return scope == "" || scope == channelType
}

func forbidScope(w http.ResponseWriter) {
	writeJSON(w, 403, map[string]string{"error": "token is scoped to another channel type"})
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
	wait, _ := strconv.Atoi(r.URL.Query().Get("wait"))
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
			writeJSON(w, 200, ops[0])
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

// proxyToLeader reverse-proxies the request to whichever pod the Lease says
// is leader, reporting whether it managed to. A failed proxy (leader
// unknown, dial refused, a handoff mid-flight) is reported false so the
// caller falls back to the ordinary 503-and-retry — never serves a half
// answer from this replica's own state.
func (s *Server) proxyToLeader(w http.ResponseWriter, r *http.Request) bool {
	target := s.leaderProxyTarget(r.Context())
	if target == "" {
		return false
	}
	u := &url.URL{Scheme: "http", Host: target}
	proxied := false
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(u)
			pr.Out.Host = u.Host
		},
		ErrorHandler: func(_ http.ResponseWriter, req *http.Request, err error) {
			log.FromContext(req.Context()).Info("leader proxy failed, falling back", "target", target, "error", err.Error())
			// No response written: the caller falls back to 503-and-retry on a false
			// return, so nothing more needs writing here. Writing a second
			// response on top of one ReverseProxy may have started would
			// panic on a non-empty body already flushed.
		},
		ModifyResponse: func(resp *http.Response) error {
			proxied = true
			return nil
		},
	}
	proxy.ServeHTTP(w, r)
	return proxied
}

// handleChannelOpAck is POST /channel/ops/{id}/ack, the hand-over (design D-17).
// From it the manager never sends the message again. For a receipt adapter it is
// also the consumption; for the rest the delivery TTL it answers starts now, and
// the adapter reports done or failed within it. Idempotent: a repeat answers the
// same reply. 404 when the message is gone (consumed, expired), 409 when it is
// held but not being offered.
func (s *Server) handleChannelOpAck(w http.ResponseWriter, r *http.Request) {
	adapter, ok := adapterParam(w, r)
	if !ok {
		return
	}
	if !scopeAllows(r, adapter) {
		forbidScope(w)
		return
	}
	if !onlyParams(w, r, "adapter", "contract") {
		return
	}
	receipt, err := s.Ops.Acknowledge(r.Context(), adapter, r.PathValue("id"))
	switch {
	case errors.Is(err, chat.ErrOpGone):
		writeJSON(w, 404, map[string]string{"error": err.Error()})
	case errors.Is(err, chat.ErrOpNotOffered):
		writeJSON(w, 409, map[string]string{"error": err.Error()})
	case err != nil:
		writeJSON(w, 503, map[string]string{"error": err.Error()})
	default:
		reply := ackReply{OK: true, Consumed: receipt.Consumed}
		if !receipt.Consumed {
			reply.DeliveryTTLSeconds = int(receipt.TTL.Round(time.Second).Seconds())
		}
		writeJSON(w, 200, reply)
	}
}

func (s *Server) handleChannelOpDone(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var res chat.OpResult
	// An EMPTY body is a valid completion: it is how close-topic reports
	// success, and how any op says "done, nothing to report".
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &res); err != nil {
			writeJSON(w, 400, map[string]string{"error": errInvalidJSON})
			return
		}
	}
	// duplicate completions are legal (at-least-once) — always 200
	s.Ops.Complete(r.Context(), r.PathValue("id"), res)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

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
		writeJSON(w, 410, reply)
	}
}

// handleChannelInbound answered a channel's inbound reply (async-command-bus
// design D-9/chat.Router.HandleMessage, both removed). A channel is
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

// deleteCascadeRequestsForActor lists rootName's own causedBy subtree
// (chat.Router.Descendants: current state, any depth) and turns it into one
// commandbus.SubmitRequest per conversation, DEEPEST-FIRST post-order,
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
// design D-c) is stamped onto EVERY request's Payload, cascade members
// included — so a command-surface delete's attribution survives into every
// task the cascade enqueues, not only the one naming the caller's own named
// target. handleCommandDelete (command.go) is the one caller now that the
// old /channel/* route calling through with an empty actor is retired.
func (s *Server) deleteCascadeRequestsForActor(ctx context.Context, rootName, actor string) ([]commandbus.SubmitRequest, error) {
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
	// same name is never swallowed as a repeat of the previous one's.
	ids := map[string]string{rootName: rootID}
	for i := range descendants {
		ids[descendants[i].Name] = descendants[i].ID
	}
	reqs := make([]commandbus.SubmitRequest, 0, len(names))
	for _, name := range names {
		id := "delete:" + name
		if ids[name] != "" {
			id += ":" + ids[name]
		}
		reqs = append(reqs, commandbus.SubmitRequest{
			Queue:     ConvQueue,
			CommandID: commandbus.CommandID(id),
			Key:       commandbus.Key(rootName),
			Payload:   convtask.Payload{Verb: convtask.VerbDelete, Conversation: name, Actor: actor}.Encode(),
		})
	}
	return reqs, nil
}

// deleteCascadeOrder turns a flat descendant list into deepest-first
// post-order, rootName last — a child's own children are visited (and so
// ordered) before it, and rootName is visited only once every other name
// has been. The algorithm itself now lives in convtask.CascadeOrder — the
// close cascade (closeCascadeRequests, task 5.3) needs the SAME ordering,
// so it is written once and shared rather than kept as two copies that
// could drift (this function stays, under its own name, only because
// cascade_delete_test.go already pins it).
func deleteCascadeOrder(rootID, rootName string, descendants []state.ConversationRecord) []string {
	return convtask.CascadeOrder(rootID, rootName, descendants)
}

func phaseOrOpen(conv *state.ConversationRecord) string {
	if conv.Phase == "" {
		return "open"
	}
	return conv.Phase
}

func (s *Server) handleChannelList(w http.ResponseWriter, r *http.Request) {
	channelType, ok := adapterParam(w, r)
	if !ok {
		return
	}
	if !scopeAllows(r, channelType) {
		forbidScope(w)
		return
	}
	var list agentopsv1alpha1.ChannelList
	if err := s.Client.List(r.Context(), &list, client.InNamespace(s.Namespaces.Control)); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	type chanOut struct {
		Name   string          `json:"name"`
		Config json.RawMessage `json:"config,omitempty"`
		// CredentialEnvPrefix locates this channel's projected credentials in
		// the adapter's own environment: Secret key K is env <prefix>K. Derived
		// from projection metadata (the secret NAME on the Channel), never from
		// Secret values.
		CredentialEnvPrefix string `json:"credentialEnvPrefix,omitempty"`
	}
	out := []chanOut{}
	for i := range list.Items {
		ch := &list.Items[i]
		if ch.Spec.Adapter != channelType {
			continue
		}
		c := chanOut{Name: ch.Name}
		if ch.Spec.Config != nil {
			c.Config = ch.Spec.Config.Raw
		}
		if ch.Spec.CredentialsSecretRef != nil {
			c.CredentialEnvPrefix = controller.CredentialEnvPrefix(ch.Name)
		}
		out = append(out, c)
	}
	writeJSON(w, 200, out)
}

func (s *Server) stateChannel(r *http.Request, w http.ResponseWriter, name string) *agentopsv1alpha1.Channel {
	var ch agentopsv1alpha1.Channel
	if err := s.Reader.Get(r.Context(), types.NamespacedName{Namespace: s.Namespaces.Control, Name: name}, &ch); err != nil {
		writeJSON(w, 404, map[string]string{"error": fmt.Sprintf("unknown channel %q", name)})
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
func (s *Server) handleStateGet(w http.ResponseWriter, r *http.Request) {
	ch := s.stateChannel(r, w, r.PathValue("channel"))
	if ch == nil {
		return
	}
	v, err := getAdapterState(r.Context(), s.AdapterState, state.AdapterStateKey(state.SurfaceChannel, ch.Name, r.PathValue("key")))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{"value": v})
}

func (s *Server) handleStatePut(w http.ResponseWriter, r *http.Request) {
	ch := s.stateChannel(r, w, r.PathValue("channel"))
	if ch == nil {
		return
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<10))
	var in struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		writeJSON(w, 400, map[string]string{"error": errInvalidJSON})
		return
	}
	key := state.AdapterStateKey(state.SurfaceChannel, ch.Name, r.PathValue("key"))
	if err := putAdapterState(r.Context(), s.AdapterState, key, in.Value); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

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

func (s *Server) handleChannelStatus(w http.ResponseWriter, r *http.Request) {
	ch := s.stateChannel(r, w, r.PathValue("name"))
	if ch == nil {
		return
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var in struct {
		Ready   bool   `json:"ready"`
		Reason  string `json:"reason,omitempty"`
		Message string `json:"message,omitempty"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		writeJSON(w, 400, map[string]string{"error": errInvalidJSON})
		return
	}
	cond := metav1.Condition{Type: "Ready", Status: metav1.ConditionTrue, Reason: "AdapterReady"}
	if !in.Ready {
		cond.Status = metav1.ConditionFalse
		cond.Reason = "AdapterError"
	}
	if in.Reason != "" {
		cond.Reason = in.Reason
	}
	cond.Message = in.Message
	patch := client.MergeFrom(ch.DeepCopy())
	apimeta.SetStatusCondition(&ch.Status.Conditions, cond)
	if err := s.Client.Status().Patch(r.Context(), ch, patch); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
