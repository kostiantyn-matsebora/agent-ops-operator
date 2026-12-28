package contract

import "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"

// Message kinds of a transcript bubble. The manager sends semantic messages, so
// the console maps one enum to another instead of sniffing a transport's markup.
const (
	// MsgAgent is agent output (an `answer`).
	MsgAgent = "agent"
	// MsgAck is a manager notice: ack, listing, refusal.
	MsgAck = "ack"
	// MsgRelay is a user message from a SIBLING channel, attributed to its sender.
	MsgRelay = "relay"
	// MsgSignal is the event that opened or advanced the conversation: neither
	// the agent speaking nor the manager.
	MsgSignal = "signal"
	// MsgLocal is typed in this console, awaiting confirmation.
	MsgLocal = "local"
)

// Message is one entry of a thread's transcript: a live op, a local bubble or a
// line rebuilt from the durable record.
type Message struct {
	ID      string `json:"id"`
	Thread  string `json:"thread"`
	Kind    string `json:"kind"`
	Sender  string `json:"sender,omitempty"`
	Text    string `json:"text"`
	At      string `json:"at"`
	Pending bool   `json:"pending,omitempty"`
	// InternalRound marks a run whose every input was a causedBy member
	// reaching back up: coordination plumbing, never counted unread.
	InternalRound bool `json:"internal,omitempty"`
	// Choices are the actions the message OFFERS, structured all the way here.
	Choices []OpChoice `json:"choices,omitempty"`
	// Payload is a signal's raw event document, carried apart from the card so
	// the browser can fold it.
	Payload string `json:"payload,omitempty"`
	// Severity is a signal's raw rating, for a surface that tints it.
	Severity string `json:"severity,omitempty"`

	// RunID names the run a buffered answer belongs to, and RecordID the input
	// a bubble stands for. They correlate the live buffer with the durable
	// record by identity, never by text, and are never sent to a browser.
	RunID    string `json:"-"`
	RecordID string `json:"-"`
}

// BlockedReason is why a conversation's runtime could not start.
type BlockedReason struct {
	// Reason is the bounded classifier: VolumeUnavailable, Unschedulable,
	// ImageUnavailable, StorageUnavailable, NotStarted.
	Reason string `json:"reason"`
	// Detail is the kubelet's own words.
	Detail string `json:"detail,omitempty"`
	// Storage marks the subset an operator should read as "your volume is broken".
	Storage bool `json:"storage"`
}

// LastMessage is the newest counted-kind message on a conversation's console
// thread, carried as a triple so the UI draws it as it draws the thread.
type LastMessage struct {
	Kind   string `json:"kind"`
	Sender string `json:"sender,omitempty"`
	Text   string `json:"text"`
}

// Summary is one conversation as the browser lists and opens it.
type Summary struct {
	Name     string `json:"name"`
	UID      string `json:"uid,omitempty"`
	Title    string `json:"title,omitempty"`
	Profile  string `json:"profile,omitempty"`
	Pipeline string `json:"pipeline,omitempty"`
	Source   string `json:"source,omitempty"`

	SignalLabels   map[string]string `json:"signalLabels,omitempty"`
	SignalSeverity string            `json:"signalSeverity,omitempty"`

	Phase        string                 `json:"phase,omitempty"`
	Inflight     *kernel.Inflight       `json:"inflight,omitempty"`
	Runs         []kernel.Run           `json:"runs,omitempty"`
	RunCount     int                    `json:"runCount"`
	Threads      []kernel.ThreadBinding `json:"threads,omitempty"`
	RuntimePod   string                 `json:"runtimePod,omitempty"`
	LastActivity string                 `json:"lastActivity,omitempty"`
	Created      string                 `json:"created,omitempty"`
	Queued       int                    `json:"queued"`

	// Joined: the console channel has a thread on this conversation, which is
	// what gives the send box a destination.
	Joined        bool           `json:"joined"`
	ConsoleThread string         `json:"consoleThread,omitempty"`
	Deleting      bool           `json:"deleting"`
	Errored       bool           `json:"errored"`
	Blocked       *BlockedReason `json:"blocked,omitempty"`
	AgeSeconds    float64        `json:"ageSeconds"`
	Toolsets      []string       `json:"toolsets,omitempty"`
	MCPConfigs    []string       `json:"mcpConfigs,omitempty"`

	Unread      bool         `json:"unread"`
	UnreadCount int          `json:"unreadCount"`
	LastMessage *LastMessage `json:"lastMessage,omitempty"`
	Presence    bool         `json:"presence"`
	Mine        bool         `json:"mine"`
	ReadAt      string       `json:"readAt,omitempty"`

	Coordinator string                     `json:"coordinator,omitempty"`
	CausedBy    *kernel.Provenance         `json:"causedBy,omitempty"`
	Budget      *kernel.ConversationBudget `json:"budget,omitempty"`
	EscalatedAt string                     `json:"escalatedAt,omitempty"`
	CloseReason string                     `json:"closeReason,omitempty"`
	Brief       string                     `json:"brief,omitempty"`

	// LastMessageAt is the newest counted message's own time. It is kept for the
	// two computations that need the TIME rather than the text (the read report
	// and mark unread's rewind) and is never sent to a browser.
	LastMessageAt string `json:"-"`
}

// Page is GET /api/conversations: one page of trees, or only the counts.
type Page struct {
	Items       []Summary           `json:"items"`
	Total       int                 `json:"total"`
	UnreadTotal int                 `json:"unreadTotal"`
	Offset      int                 `json:"offset"`
	Limit       int                 `json:"limit"`
	Scopes      map[string]int      `json:"scopes,omitempty"`
	Facets      map[string][]string `json:"facets,omitempty"`
}

// RuntimePodStatus is the pod a conversation runs in, as the detail shows it.
type RuntimePodStatus struct {
	Phase   string `json:"phase"`
	Problem string `json:"problem"`
	Node    string `json:"node"`
}

// View is one conversation projected into what its page shows, minus the two
// parts that arrive on streams of their own: the transcript and the activity.
type View struct {
	Conversation     Summary           `json:"conversation"`
	Object           *kernel.Object    `json:"object"`
	YAML             string            `json:"yaml"`
	Archived         bool              `json:"archived"`
	RuntimePodStatus *RuntimePodStatus `json:"runtimePodStatus,omitempty"`
	JoinHint         map[string]string `json:"joinHint,omitempty"`
}

// Detail is GET /api/conversations/{name}: the view, its transcript and the
// activity events of its runs.
type Detail struct {
	View
	Transcript []Message              `json:"transcript"`
	Events     []kernel.ActivityEvent `json:"events"`
}

// ChannelFeed is GET /api/conversations/channel-feed: what the manager sent the
// console channel with no conversation behind it.
type ChannelFeed struct {
	Channel  string    `json:"channel"`
	Messages []Message `json:"messages"`
}

// Entry is one thing a person may type, as the composer offers it.
type Entry struct {
	Kind        string `json:"kind"` // builtin | pipeline
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
	// Position is `general` (the composer that starts a conversation) or
	// `thread` (the one attached to an existing conversation).
	Position string `json:"position"`
	Profile  string `json:"profile,omitempty"`
}

// Vocabulary is GET /api/conversations/vocabulary.
type Vocabulary struct {
	Entries  []Entry           `json:"entries"`
	Revision string            `json:"revision,omitempty"`
	Icons    map[string]string `json:"icons"`
}

// OriginationSource is the SignalSource the console originates from.
type OriginationSource struct {
	Name     string `json:"name"`
	Wired    bool   `json:"wired"`
	Reason   string `json:"reason,omitempty"`
	Message  string `json:"message,omitempty"`
	Pipeline string `json:"pipeline,omitempty"`
	Profile  string `json:"profile,omitempty"`
	// Patch is the exact edit that claims this source, shown when nothing does.
	Patch string `json:"patch,omitempty"`
}

// Sources is GET /api/conversations/sources.
type Sources struct {
	Sources      []OriginationSource `json:"sources"`
	CanOriginate bool                `json:"canOriginate"`
	WriteEnabled bool                `json:"writeEnabled"`
}

// GraphNode is one vertex of a conversation's own graph.
type GraphNode struct {
	ID         string        `json:"id"`
	Kind       string        `json:"kind"`
	Name       string        `json:"name"`
	Health     kernel.Health `json:"health"`
	Reason     string        `json:"reason,omitempty"`
	Message    string        `json:"message,omitempty"`
	Icon       string        `json:"icon,omitempty"`
	Image      string        `json:"image,omitempty"`
	ServedBy   string        `json:"servedBy,omitempty"`
	Phase      string        `json:"phase,omitempty"`
	RuntimePod string        `json:"runtimePod,omitempty"`
	Active     int           `json:"active"`
	Recent     int           `json:"recent"`
}

// GraphEdge is one directed reference of a conversation's own graph.
type GraphEdge struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Kind     string `json:"kind"`
	Dangling bool   `json:"dangling,omitempty"`
}

// Graph is the forensic view: what a conversation involved and what moved
// between those things, built from its OWN recorded bindings.
type Graph struct {
	Nodes  []GraphNode            `json:"nodes"`
	Edges  []GraphEdge            `json:"edges"`
	Events []kernel.ActivityEvent `json:"events"`
	// Diverged reports that the attributed Pipeline's CURRENT wiring differs
	// from what the conversation recorded.
	Diverged bool     `json:"diverged"`
	Pipeline string   `json:"pipeline,omitempty"`
	Drift    []string `json:"drift,omitempty"`
}

// Batch outcomes.
const (
	OutcomeClosed  = "closed"
	OutcomeDeleted = "deleted"
	OutcomeMarked  = "marked"
	OutcomeSkipped = "skipped"
	OutcomeFailed  = "failed"
)

// Result is one conversation's outcome in a batch.
type Result struct {
	Name    string `json:"name"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
}

// Started is the answer to a start request that the manager accepted.
type Started struct {
	Source string `json:"source"`
	Note   string `json:"note"`
}

// ConversationEvent is the `conversation` stream event: one Conversation change
// projected for one connection.
type ConversationEvent struct {
	Type string   `json:"type"`
	Name string   `json:"name,omitempty"`
	Row  *Summary `json:"row,omitempty"`
	View *View    `json:"view,omitempty"`
}

// RefusalKind classes why a handler declined a request, so the HTTP edge can
// pick a status without the handler knowing HTTP.
type RefusalKind int

// Refusal kinds.
const (
	RefusedInvalid RefusalKind = iota + 1
	RefusedForbidden
	RefusedNotFound
	RefusedConflict
	RefusedUnavailable
	RefusedUpstream
)

// Refusal is a request declined with the reason in the caller's words. Detail
// carries extra named fields (a fix, a reason) answered beside the message.
type Refusal struct {
	Kind    RefusalKind
	Message string
	Detail  map[string]string
}

// Error implements error.
func (r *Refusal) Error() string { return r.Message }

// PageSize bounds one page, counted in TREES (a root with every conversation
// under it), never in rows: a page cut at N rows separated a coordinator from
// the members the list draws beneath it. It is also the cap of every batch.
const PageSize = 50

// Filter is the server-side filter set. Filtering happens HERE, not
// in the browser: an event storm makes thousands of conversations, and shipping
// them all so the client can hide most is how a viewer becomes an API-server
// problem.
type Filter struct {
	Phase    string
	Pipeline string
	Profile  string
	Channel  string
	Errored  bool
	// Unread narrows to conversations whose console thread carries a
	// counted-kind message (signal, agent, relay) after the reader's
	// watermark. Evaluated server-side like every other filter, so a
	// narrowed list still reports a correct total and pages correctly.
	Unread bool
	// Mine narrows to conversations the requesting reader themselves started
	// (Summary.Mine).
	Mine   bool
	MaxAge float64 // seconds; 0 = no bound
	Search string
}
