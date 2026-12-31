//go:build conformance

// Package conformance verifies every adapter BLACK-BOX: it builds the
// adapter's binary, starts it with the contract environment, and speaks the
// adapter contracts to it from a fake manager on the other side. Nothing here
// is imported by an adapter — every adapter module keeps zero dependencies
// outside its own directory — and what is tested is the artifact that ships.
//
// It runs behind the `conformance` build tag so the manager's ordinary
// `go test ./...` does not build seven binaries:
//
//	cd platform/manager && go test -tags conformance ./test/conformance/
//
// No cluster, no network beyond loopback, no credentials. Adapters that reach a
// third party are pointed at a local double through their configured endpoint:
// the fake Bot API (test/fakebotapi) for Telegram, a fake API server for the
// console and k8s-events, a fake Home Assistant websocket for signal-ha, a
// fake Pulse REST API for signal-pulse's webhook registration.
package conformance

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const (
	headerContentType = "Content-Type"
	mimeEventStream   = "text/event-stream"
	mimeJSON          = "application/json"
	headerVocabulary  = "X-Agentops-Vocabulary-Revision"
	errRejected       = "rejected by the conformance fake"
	// headerSignalContract and fakeSignalContractVersion mirror
	// internal/httpapi/signals.go's SignalAdapterContractVersion (design D-f,
	// channel-output-only): every /signal/* response here carries it, set
	// FIRST exactly as the real signalAuth wrapper does, so a reply-capable
	// adapter's own version gate (e.g. signals/telegram's ReadyForReplies)
	// sees the same signal this fake's other routes rely on.
	headerSignalContract      = "X-Agentops-Signal-Contract"
	fakeSignalContractVersion = "2.7.0"
)

// ChannelInfo is one served channel, as GET /channel/channels lists it.
type ChannelInfo struct {
	Name                string          `json:"name"`
	Config              json.RawMessage `json:"config,omitempty"`
	CredentialEnvPrefix string          `json:"credentialEnvPrefix,omitempty"`
}

// SourceInfo is one served signal source, as GET /signal/sources lists it.
type SourceInfo = ChannelInfo

// OpsRequest is one GET /channel/ops as the fake saw it.
type OpsRequest struct {
	Adapter  string
	Contract string
	Wait     int
	Refused  bool // no or outdated contract= → 400
	Stream   bool // GET /channel/ops/stream, a receipt adapter's SSE stream
}

// Completion is one POST /channel/ops/{id}/done: the adapter's report, done or
// (with Error) failed. For a receipt adapter (the console) it is the
// acknowledgement, which is all that adapter ever sends: the op is consumed there.
type Completion struct {
	ID       string
	ThreadID string
	Error    string
}

// WorkRequest is one GET /work as the fake saw it.
type WorkRequest struct {
	Convo string
	Pod   string
	Wait  int
}

// WorkCompletion is one POST /work/done. Raw carries the decoded body
// unmodified — field PRESENCE matters to this contract (API-5/API-7/API-9
// all turn on whether a key was sent at all, not just its value), which a
// parsed Go struct with omitempty would already have thrown away.
type WorkCompletion struct {
	RunID string
	Convo string
	Raw   map[string]any
}

// workLatest is the latest-wins pair /work/done tracks per conversation.
type workLatest struct {
	ContextID string
	Brief     string
}

// StatusReport is one POST /channel/channels/{name}/status or
// /signal/sources/{name}/status.
type StatusReport struct {
	Name    string
	Ready   bool
	Reason  string
	Message string
}

// SignalPost is one POST /signal/inbound.
type SignalPost struct {
	Source  string           `json:"source"`
	Signals []map[string]any `json:"signals"`
	// Rejected is true when the fake was configured to refuse it.
	Rejected bool `json:"-"`
	Bearer   bool `json:"-"`
}

// FakeManager is the manager's adapter-facing surface, recording everything.
type FakeManager struct {
	Token string
	// ContractVersion is what /channel/ops requires; "3" today
	// (conversation-identity bumped it from "2" — this fake must move in
	// lockstep with every shipped adapter it stands in for, or every
	// adapter now declaring "3" is refused here instead of exercised).
	ContractVersion string

	srv *httptest.Server

	mu   sync.Mutex
	cond *sync.Cond

	// The state read surface's Conversations (docs/contracts.md, "The state
	// read surface"): what the console reads instead of the Kubernetes API.
	convs      map[string]map[string]any
	convRev    int
	stateFail  map[string]int // conversation name -> status its single read answers
	stateWatch []chan []byte
	channels   []ChannelInfo
	sources    []SourceInfo
	queue      []json.RawMessage // ops offered and not yet acknowledged, in order
	acks       []string          // the id of every op acknowledged, in order
	workQueue  []json.RawMessage // work units to serve, in order — see QueueWork

	opsRequests   []OpsRequest
	completions   []Completion
	statusReports []StatusReport
	signalPosts   []SignalPost
	state         map[string]string // "<kind>/<name>/<key>" → value
	unauthorized  int
	listed        map[string]int // "channel:<adapter>" / "signal:<adapter>" → count

	workRequests    []WorkRequest
	workCompletions []WorkCompletion
	// workState is the ONE stateful fact /work/done keeps about its own body
	// (API-5): runtimeContextId/brief are latest-wins, so a report that omits
	// either must leave the previously recorded value untouched rather than
	// clearing it. Everything else about a completion is just RECORDED, never
	// interpreted — see workCompletions.
	workState map[string]workLatest

	rejectWorkDone int // HTTP status to answer POST /work/done with; 0 = accept

	rejectSignals int // HTTP status to answer /signal/inbound with; 0 = accept
	// deliveryTTLSeconds is what every acknowledgement answers, as the real
	// manager's per-kind delivery TTL does (design D-17). Defaults to the stable
	// kind's 600 and is overridable so the retry-budget conformance assertion
	// can run against a TTL small enough to finish in test time.
	deliveryTTLSeconds int
	// receiptAdapters are the adapters whose acknowledgement is only their
	// receipt: the fake consumes the op there, as the real manager does for
	// them. Every other adapter reports done or failed.
	receiptAdapters map[string]bool
	// rejectOpsAsNonLeader counts down the next /channel/ops polls answered
	// with 503 before falling back to the ordinary 204/200 behavior —
	// durable-chat-ops-broker's non-leader rejection, simulated without a
	// second manager process.
	rejectOpsAsNonLeader int
	// failAcks counts down the next acknowledgements answered 500 with the op
	// left offered — the one way a receipt adapter is ever offered an op twice.
	failAcks int
	// doneCalls is the id of every POST /channel/ops/{id}/done, in order —
	// kept apart from completions, which an acknowledgement also feeds for a
	// receipt adapter.
	doneCalls []string

	// retiredHits counts a call to one of the five routes channel-output-only
	// retired (design D-f), keyed "METHOD PATH" — a channel adapter under
	// test must never reach one of these again.
	retiredHits map[string]int

	// CommandToken guards /command/* (design D-a), a FOURTH credential,
	// distinct from Token — unset (the default) answers 503 exactly as the
	// real manager's commandAuth does when COMMAND_TOKEN is unset.
	CommandToken    string
	commandRequests []CommandRequest

	// threads is GET /signal/threads' backing store (design D-d(4)/D-i),
	// keyed by channel+NUL+threadID — set with SetThread/SetThreadNoCorrelation.
	threads map[string]threadEntry

	// convsByID maps a Conversation's system ID back to the Name it is
	// stored under in convs — SetConversation keeps it current, and the
	// reply lane below resolves addressed signals through it exactly as
	// the real manager's plain Get-by-ID does (design D-i).
	convsByID map[string]string
	// convInputs records, per conversation NAME, every reply payload this
	// fake's reply-lane validation accepted — the observable stand-in for
	// the real Conversation record's appended Inputs.
	convInputs map[string][]string
	// relayed records, per conversation NAME, the ordered list of channels
	// an accepted reply was relayed to — every bound channel EXCEPT the
	// one the label named (design D-d(2)'s echo exclusion).
	relayed map[string][]string
	// replyDrops is every addressed reply this fake's validation refused,
	// in order — the fake's stand-in for the real Signal CR's
	// status.reason (replysignal.go).
	replyDrops []ReplyDrop
	// cooldownBlocking marks a source whose would-be cooldown window is
	// open (design D-d(1)): an UNADDRESSED signal from it is silently
	// withheld, same fire-and-forget shape the real ingest cooldown
	// answers with, while an ADDRESSED reply from the very same source is
	// always exempt and lands regardless.
	cooldownBlocking map[string]bool
	// cooldownDrops counts, per source, how many unaddressed signals
	// cooldownBlocking silently withheld.
	cooldownDrops map[string]int

	// traceRejectCode forces every POST /work/trace to answer with this
	// status (0 = accept) — RT-6's injected manager-side failure, which a
	// runtime must absorb and never retry.
	traceRejectCode int
	// traceRejectRuns names a run id POST /work/trace answers 404 for —
	// RT-6.1's "the manager no longer knows this run", simulated without an
	// actually-deleted Conversation.
	traceRejectRuns map[string]bool
	// tracePosts is every POST /work/trace this fake has seen, in order,
	// whatever it answered.
	tracePosts []TracePost
	// traceStateAccess names an adapter that sees every conversation's trace
	// (MGR-17's `stateAccess: true` row). Absent means bound-channel reach
	// only.
	traceStateAccess map[string]bool
	// traceSubs is every open GET /channel/trace/stream connection.
	traceSubs []*traceSubscriber
	// traceStreamRequests is the adapter= of every GET
	// /channel/trace/stream call this fake has seen, in order — OPS-28's
	// whole opt-in: an adapter absent here owes nothing new.
	traceStreamRequests []string
}

// TracePost is one POST /work/trace as the fake saw it. Events is the
// decoded "events" array kept whole — like WorkCompletion.Raw, field
// PRESENCE is part of what API-13/API-14 require, which a typed struct with
// omitempty would already have thrown away.
type TracePost struct {
	Events []map[string]any
	Status int // what the fake answered: 200, an injected 404 (RT-6.1) or 5xx (RT-6).
}

// traceSubscriber is one open GET /channel/trace/stream connection
// (docs/contracts/channel-adapter.md).
type traceSubscriber struct {
	adapter     string
	stateAccess bool
	ch          chan []byte
}

// threadEntry is one GET /signal/threads answer. An empty CorrelationID
// means the conversation predates correlation ids (409), mirroring
// handleSignalThreads' own distinction.
type threadEntry struct {
	ConversationID string
	CorrelationID  string
}

// Reply drop reasons (signal-adapter-contract's validation table, plus
// coordination-loop's self-input guard) — mirrored verbatim from
// internal/httpapi/replysignal.go's own named constants, so a scenario
// here and the real manager's own tests name identical strings.
const (
	ReplyDropConversationUnknown = "conversation_unknown"
	ReplyDropCorrelationMismatch = "correlation_mismatch"
	ReplyDropConversationClosed  = "conversation_closed"
	ReplyDropChannelNotBound     = "channel_not_bound"
	ReplyDropSelfInput           = "self_input"
)

// ReplyDrop is one addressed reply this fake's validation refused.
type ReplyDrop struct {
	ConversationID string
	Reason         string
}

// CommandRequest is one /command/* call this fake has seen.
type CommandRequest struct {
	Verb           string // close, reopen, delete, reset-context, read
	Conversation   string
	Actor          string
	ConversationID string
}

// SetDeliveryTTLSeconds changes the delivery TTL every acknowledgement answers
// from here on. See the field's own doc comment.
func (f *FakeManager) SetDeliveryTTLSeconds(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deliveryTTLSeconds = n
}

// FailNextAcks makes the next n acknowledgements answer 500 and leave their op
// offered, so the adapter is offered it again after reconnecting.
func (f *FakeManager) FailNextAcks(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failAcks = n
}

// DoneCalls returns the id of every op reported through /done so far.
func (f *FakeManager) DoneCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.doneCalls...)
}

// Acks returns the id of every op acknowledged so far, in order.
func (f *FakeManager) Acks() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.acks...)
}

// RejectOpsAsNonLeader makes the fake answer the next n GET /channel/ops
// polls with 503 (Retry-After: 0), exactly as a manager replica that is not
// the current leader does. A conforming adapter must retry at once rather
// than treating it as a failure.
func (f *FakeManager) RejectOpsAsNonLeader(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rejectOpsAsNonLeader = n
}

// NewFakeManager starts the fake. Every adapter-facing endpoint requires the
// bearer token, as the real manager does. Its cleanup is registered FIRST so
// it runs LAST: cleanups are LIFO, and closing the server while an adapter
// process still holds a long-poll blocks forever.
func NewFakeManager(t *testing.T, token string) *FakeManager {
	t.Helper()
	f := &FakeManager{Token: token, ContractVersion: "3", state: map[string]string{}, listed: map[string]int{}, deliveryTTLSeconds: 600, receiptAdapters: map[string]bool{"console": true},
		workState: map[string]workLatest{}, retiredHits: map[string]int{}, threads: map[string]threadEntry{},
		convsByID: map[string]string{}, convInputs: map[string][]string{}, relayed: map[string][]string{},
		cooldownBlocking: map[string]bool{}, cooldownDrops: map[string]int{}}
	t.Cleanup(func() { f.Close() })
	f.cond = sync.NewCond(&f.mu)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	// GET /work, POST /work/done and POST /work/trace carry no bearer
	// requirement in the real contract (docs/contracts/runtime.md) — a
	// runtime's Control.Poll/Report/TraceSender send no Authorization header
	// at all (design D6: the trace post is the SAME trust boundary as
	// /work/done) — so these three, alone among every route below, are
	// registered unauthenticated.
	mux.HandleFunc("GET /work", f.handleWork)
	mux.HandleFunc("POST /work/done", f.handleWorkDone)
	mux.HandleFunc("POST /work/trace", f.handleWorkTrace)
	auth := f.bearerAuth(token)
	f.registerStateRoutes(mux, auth)
	f.registerChannelRoutes(mux, auth)

	f.registerCommandRoutes(mux)

	f.registerSignalRoutes(mux, auth)

	f.registerConsoleRoutes(mux, auth)
	f.srv = httptest.NewServer(mux)
	return f
}

// bearerAuth wraps a route in the bearer-token check every authenticated route
// of the real manager carries, counting a refusal.
func (f *FakeManager) bearerAuth(token string) func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") != token {
				f.mu.Lock()
				f.unauthorized++
				f.mu.Unlock()
				writeJSON(w, 401, map[string]string{"error": "unauthorized"})
				return
			}
			next(w, r)
		}
	}
}

func (f *FakeManager) registerStateRoutes(mux *http.ServeMux, auth func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("GET /state/conversations", auth(f.stateList))
	mux.HandleFunc("GET /state/conversations/stream", auth(f.stateStream))
	mux.HandleFunc("GET /state/conversations/{name}", auth(f.stateOne))
	// Signals are served empty: no conformance case seeds one.
	mux.HandleFunc("GET /state/signals", auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"revision": "r1", "items": []any{}})
	}))
	mux.HandleFunc("GET /state/signals/stream", auth(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(headerContentType, mimeEventStream)
		w.WriteHeader(200)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		<-r.Context().Done()
	}))
}

func (f *FakeManager) registerChannelRoutes(mux *http.ServeMux, auth func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("GET /channel/ops", auth(f.handleOps))
	mux.HandleFunc("GET /channel/ops/stream", auth(f.handleOpsStream))
	mux.HandleFunc("GET /channel/trace/stream", auth(f.handleChannelTraceStream))
	mux.HandleFunc("POST /channel/ops/{id}/ack", auth(f.handleAck))
	mux.HandleFunc("POST /channel/ops/{id}/done", auth(f.handleDone))
	// POST /channel/inbound is RETIRED (design D-f, channel-output-only): a
	// channel adapter is output-only now, and a reply travels as a chat
	// signal over POST /signal/inbound instead. See retiredRoute below —
	// every channel scenario asserts RetiredHits stays 0 for every one of
	// the five routes this mirrors.
	mux.HandleFunc("POST /channel/inbound", auth(f.retiredRoute("POST /channel/inbound",
		"retired in channel contract 4.0.0: a reply is a chat signal",
		"POST /signal/inbound with kind chat")))
	mux.HandleFunc("GET /channel/channels", auth(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.listed["channel:"+r.URL.Query().Get("adapter")]++
		out := append([]ChannelInfo{}, f.channels...)
		f.cond.Broadcast()
		f.mu.Unlock()
		writeJSON(w, 200, out)
	}))
	mux.HandleFunc("GET /channel/vocabulary", auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"revision": "r1", "entries": []any{}})
	}))
	mux.HandleFunc("GET /channel/state/{channel}/{key}", auth(f.stateGet("channel")))
	mux.HandleFunc("PUT /channel/state/{channel}/{key}", auth(f.statePut("channel")))
	mux.HandleFunc("POST /channel/channels/{name}/status", auth(f.handleStatus))
	// The remaining four retired routes (design D-f): marking read, reopen,
	// delete and reset-context all moved to /command/* (design D-a/D-b).
	mux.HandleFunc("POST /channel/read", auth(f.retiredRoute("POST /channel/read",
		"retired in channel contract 4.0.0: marking a thread read is a command",
		"POST /command/conversations/read")))
	mux.HandleFunc("POST /channel/conversations/{name}/reopen", auth(f.retiredRoute("POST /channel/conversations/{name}/reopen",
		"retired in channel contract 4.0.0: reopening a conversation is a command",
		"POST /command/conversations/{name}/reopen")))
	mux.HandleFunc("POST /channel/conversations/{name}/delete", auth(f.retiredRoute("POST /channel/conversations/{name}/delete",
		"retired in channel contract 4.0.0: deleting a conversation is a command",
		"POST /command/conversations/{name}/delete")))
	mux.HandleFunc("POST /channel/conversations/{name}/reset-context", auth(f.retiredRoute("POST /channel/conversations/{name}/reset-context",
		"retired in channel contract 4.0.0: resetting context is a command",
		"POST /command/conversations/{name}/reset-context")))
}

func (f *FakeManager) registerCommandRoutes(mux *http.ServeMux) {
	// /command/* (design D-a/D-b, conversation-commands): the FOURTH
	// credential, reach stated by it alone — no channel binding, unlike
	// every /channel/* route above.
	mux.HandleFunc("POST /command/conversations/{name}/close", f.commandAuth(f.handleCommandVerb("close")))
	mux.HandleFunc("POST /command/conversations/{name}/reopen", f.commandAuth(f.handleCommandVerb("reopen")))
	mux.HandleFunc("POST /command/conversations/{name}/delete", f.commandAuth(f.handleCommandVerb("delete")))
	mux.HandleFunc("POST /command/conversations/{name}/reset-context", f.commandAuth(f.handleCommandVerb("reset-context")))
	mux.HandleFunc("POST /command/conversations/read", f.commandAuth(f.handleCommandRead))
}

func (f *FakeManager) registerSignalRoutes(mux *http.ServeMux, auth func(http.HandlerFunc) http.HandlerFunc) {
	// signalAuth sets X-Agentops-Signal-Contract FIRST, exactly as the real
	// manager's own signalAuth wrapper does (design D-f) — a reply-capable
	// adapter's version gate (e.g. signals/telegram's ReadyForReplies) must
	// see it on every /signal/* response, success or refusal alike.
	signalAuth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(headerSignalContract, fakeSignalContractVersion)
			auth(next)(w, r)
		}
	}
	mux.HandleFunc("POST /signal/inbound", signalAuth(f.handleSignalInbound))
	mux.HandleFunc("GET /signal/sources", signalAuth(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.listed["signal:"+r.URL.Query().Get("adapter")]++
		out := append([]SourceInfo{}, f.sources...)
		f.cond.Broadcast()
		f.mu.Unlock()
		writeJSON(w, 200, out)
	}))
	mux.HandleFunc("GET /signal/state/{source}/{key}", signalAuth(f.stateGet("signal")))
	mux.HandleFunc("PUT /signal/state/{source}/{key}", signalAuth(f.statePut("signal")))
	mux.HandleFunc("POST /signal/sources/{name}/status", signalAuth(f.handleStatus))
	mux.HandleFunc("GET /signal/threads", signalAuth(f.handleSignalThreads))
}

func (f *FakeManager) registerConsoleRoutes(mux *http.ServeMux, auth func(http.HandlerFunc) http.HandlerFunc) {
	// The console reads these too; nothing conformance asserts on them.
	mux.HandleFunc("GET /activity", auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"events": []any{}, "next": 0})
	}))
	mux.HandleFunc("GET /activity/stream", auth(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(headerContentType, mimeEventStream)
		w.WriteHeader(200)
		<-r.Context().Done()
	}))
	mux.HandleFunc("POST /activity", auth(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	mux.HandleFunc("GET /status", auth(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]any{}) }))
}

// URL is the manager base URL for MANAGER_URL.
func (f *FakeManager) URL() string { return f.srv.URL }

// Close stops the fake, dropping in-flight long-polls rather than waiting
// for them.
func (f *FakeManager) Close() {
	f.srv.CloseClientConnections()
	f.srv.Close()
}

// ServeChannels sets the channel listing.
func (f *FakeManager) ServeChannels(infos ...ChannelInfo) {
	f.mu.Lock()
	f.channels = infos
	f.mu.Unlock()
}

// ServeSources sets the source listing.
func (f *FakeManager) ServeSources(infos ...SourceInfo) {
	f.mu.Lock()
	f.sources = infos
	f.mu.Unlock()
}

// Seed writes a state value the adapter will read back.
func (f *FakeManager) Seed(kind, name, key, value string) {
	f.mu.Lock()
	f.state[kind+"/"+name+"/"+key] = value
	f.mu.Unlock()
}

// State reads a value the adapter persisted.
func (f *FakeManager) State(kind, name, key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state[kind+"/"+name+"/"+key]
}

// QueueOp queues one op, as raw JSON, to be served on the next long-poll.
// Queue the same op twice to exercise at-least-once delivery.
func (f *FakeManager) QueueOp(op map[string]any) {
	raw, _ := json.Marshal(op)
	f.mu.Lock()
	f.queue = append(f.queue, raw)
	f.cond.Broadcast()
	f.mu.Unlock()
}

// QueueWork queues one work unit, as raw JSON, to be served on the next
// GET /work long-poll. Mirrors QueueOp.
func (f *FakeManager) QueueWork(unit map[string]any) {
	raw, _ := json.Marshal(unit)
	f.mu.Lock()
	f.workQueue = append(f.workQueue, raw)
	f.cond.Broadcast()
	f.mu.Unlock()
}

// RejectWorkDone makes /work/done answer with the status code (0 accepts).
// Mirrors RejectInbound.
func (f *FakeManager) RejectWorkDone(code int) {
	f.mu.Lock()
	f.rejectWorkDone = code
	f.mu.Unlock()
}

// WorkRequests returns every GET /work the fake has seen so far.
func (f *FakeManager) WorkRequests() []WorkRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]WorkRequest{}, f.workRequests...)
}

// WorkCompletions returns every accepted POST /work/done so far.
func (f *FakeManager) WorkCompletions() []WorkCompletion {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]WorkCompletion{}, f.workCompletions...)
}

// WorkState reads the latest-wins runtimeContextId/brief this fake has
// recorded for convo (API-5) — the one derived fact /work/done keeps,
// updated only when a report actually carries the field.
func (f *FakeManager) WorkState(convo string) (contextID, brief string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.workState[convo]
	return st.ContextID, st.Brief
}

// RejectSignals makes /signal/inbound answer with the status code (0 accepts).
func (f *FakeManager) RejectSignals(code int) {
	f.mu.Lock()
	f.rejectSignals = code
	f.mu.Unlock()
}

// RejectWorkTrace makes every POST /work/trace answer with code (0 accepts)
// — RT-6's injected manager-side failure, which a runtime must drop and
// never retry or let cost the run.
func (f *FakeManager) RejectWorkTrace(code int) {
	f.mu.Lock()
	f.traceRejectCode = code
	f.mu.Unlock()
}

// RejectWorkTraceRun makes POST /work/trace answer 404 for any batch naming
// runID — RT-6.1's "a run id the manager no longer knows", which must end
// trace sending for that run alone.
func (f *FakeManager) RejectWorkTraceRun(runID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.traceRejectRuns == nil {
		f.traceRejectRuns = map[string]bool{}
	}
	f.traceRejectRuns[runID] = true
}

// TracePosts returns every POST /work/trace this fake has seen, in order.
func (f *FakeManager) TracePosts() []TracePost {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]TracePost{}, f.tracePosts...)
}

// SetTraceStateAccess marks adapter as a `stateAccess: true` subscriber,
// seeing every conversation's trace (MGR-17) — must be called before that
// adapter's GET /channel/trace/stream connects, since reach is read once at
// connect time, exactly as a real ChannelAdapter's stateAccess is read once
// per connection.
func (f *FakeManager) SetTraceStateAccess(adapter string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.traceStateAccess == nil {
		f.traceStateAccess = map[string]bool{}
	}
	f.traceStateAccess[adapter] = true
}

// TraceStreamRequests returns the adapter= of every GET
// /channel/trace/stream call this fake has seen, in order — OPS-28: an
// adapter that never subscribes must never appear here.
func (f *FakeManager) TraceStreamRequests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.traceStreamRequests...)
}

// Listed reports how many times an adapter listed its channels or sources.
func (f *FakeManager) Listed(kind, adapter string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listed[kind+":"+adapter]
}

func (f *FakeManager) OpsRequests() []OpsRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]OpsRequest{}, f.opsRequests...)
}

func (f *FakeManager) Completions() []Completion {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Completion{}, f.completions...)
}

func (f *FakeManager) StatusReports() []StatusReport {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]StatusReport{}, f.statusReports...)
}

func (f *FakeManager) SignalPosts() []SignalPost {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SignalPost{}, f.signalPosts...)
}

func (f *FakeManager) Unauthorized() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.unauthorized
}
