package kernel

import "encoding/json"

// ThreadBinding pins one bound channel to its thread id, and carries how far
// that channel has read it. The watermark is per THREAD, so a conversation read
// on Telegram is still unread here.
type ThreadBinding struct {
	Channel  string `json:"channel"`
	ThreadID string `json:"threadId"`
	// Readers is the per-IDENTITY overlay; ReadAt below stays the channel-wide
	// mark and is what a reader with no entry inherits.
	Readers []ReaderMark `json:"readers,omitempty"`
	// ReadAt is the manager-written watermark; ReadTracked marks a binding
	// created after read reporting existed. A binding WITHOUT it predates the
	// mechanism and is treated as READ — otherwise the first upgrade presents
	// every conversation in the namespace as new.
	ReadAt      string `json:"readAt,omitempty"`
	ReadTracked bool   `json:"readTracked,omitempty"`
}

// ReaderMark is one identity's watermark, keyed by an opaque salted hash.
type ReaderMark struct {
	Key    string `json:"key"`
	ReadAt string `json:"readAt,omitempty"`
}

// Watermark resolves how far a reader has seen this thread: their own mark, and
// the channel-wide one when they have no entry — which is equally the answer
// for a newcomer and for someone the LRU evicted.
func (t ThreadBinding) Watermark(reader string) string {
	if reader != "" {
		for _, r := range t.Readers {
			if r.Key == reader {
				return r.ReadAt
			}
		}
	}
	return t.ReadAt
}

// Run is one completed agent run from status.runs[].
type Run struct {
	RunID      string `json:"runId"`
	JobKind    string `json:"jobKind,omitempty"`
	Status     string `json:"status"`
	ExitCode   *int32 `json:"exitCode,omitempty"`
	Result     string `json:"result,omitempty"`
	StartedAt  string `json:"startedAt,omitempty"`
	FinishedAt string `json:"finishedAt,omitempty"`
	// Inputs are the messages this run consumed — the DURABLE half of a
	// conversation's questions, kept where the run keeps its answer. Absent on
	// runs recorded before the manager kept them, which is why a thread from
	// before this change still reads as answers alone.
	Inputs []RecordedInput `json:"inputs,omitempty"`
	// Turns and ToolCalls are this run's own model/tool call diagnostics,
	// DERIVED by attachRunCalls from the activity feed's `model.call` /
	// `tool.call` hops for this RunID — never read off the Conversation. The
	// manager's own work contract is explicit that it writes neither to the
	// Conversation (docs/contracts.md, "What the run did: turns[] and
	// toolCalls[]"): that telemetry is recorded as activity hops only. Both
	// are absent on a run whose runtime reported neither, or one outside the
	// activity window.
	Turns     []RunTurn     `json:"turns,omitempty"`
	ToolCalls []RunToolCall `json:"toolCalls,omitempty"`
}

// RunTurn is one model call a run made, read off a `model.call` activity hop.
// Field names match the work contract's own `turns[]` exactly
// (docs/contracts.md).
type RunTurn struct {
	Model               string `json:"model,omitempty"`
	TokensIn            *int64 `json:"tokensIn,omitempty"`
	TokensOut           *int64 `json:"tokensOut,omitempty"`
	CacheReadTokens     *int64 `json:"cacheReadTokens,omitempty"`
	CacheCreationTokens *int64 `json:"cacheCreationTokens,omitempty"`
	StopReason          string `json:"stopReason,omitempty"`
}

// RunToolCall is one tool call a run made, read off a `tool.call` activity
// hop. Field names match the work contract's own `toolCalls[]` exactly
// (docs/contracts.md).
type RunToolCall struct {
	Tool        string `json:"tool,omitempty"`
	Server      string `json:"server,omitempty"`
	DurationMs  *int64 `json:"durationMs,omitempty"`
	ResultBytes *int64 `json:"resultBytes,omitempty"`
}

// RecordedInput is one message a run consumed, as the Conversation records it.
type RecordedInput struct {
	ID   string `json:"id"`
	Type string `json:"type,omitempty"`
	Text string `json:"text,omitempty"`
	// Truncated: Text is the beginning of a larger payload, not the whole of it.
	Truncated bool `json:"truncated,omitempty"`
	// Surface is the channel the message was typed on, empty when no surface
	// displayed it — an alert, a job tick, a posted task.
	Surface string `json:"surface,omitempty"`
	Sender  string `json:"sender,omitempty"`
	// Origin is the input's OriginKind ("signal" | "channel" | "member" |
	// "manager"), the field name matching the manager's own API exactly
	// (api/v1alpha1.RecordedInput). Two values this console acts on: "member"
	// is a task `invoke` handed down, or a member's result routed back up
	// (coordination-loop) — both coordination-internal, never a human-facing
	// card. "manager" is an input the manager itself appended under a rule of
	// its own (coordinator-move-per-turn) — shown like a signal, attributed to
	// the manager, never to a SignalSource. A genuine surfaceless signal (an
	// alert, a job tick) also records Surface as "", so Surface alone cannot
	// tell these apart — this is the field that can. Empty on an input
	// recorded before this field existed.
	Origin     string `json:"origin,omitempty"`
	ReceivedAt string `json:"receivedAt,omitempty"`
}

// OriginMember is recordedSignalCard's sibling fact: an input whose Origin is
// this is coordination plumbing between a conversation and its own causedBy
// member — already shown in full by the invoke card console-conversation-tree
// builds straight from that member's own transcript (ThreadPane.tsx,
// MemberInvocationExchange). Rendering it AGAIN here, as a generic signal
// card, duplicated a member's result on the page it was invoked from (item
// #15 QA, bug 2) — matches api/v1alpha1.OriginMember exactly.
const OriginMember = "member"

// OriginManager is the input the MANAGER itself appended, under a rule of its
// own — nobody typed it, no signal carried it, no edge was crossed
// (api/v1alpha1.OriginManager; today the only rule is `move-per-turn`, the
// corrective input a Coordinator root receives after a turn that made no
// move). It is NOT plumbing: a person watching the thread is meant to see the
// hand-back, so it renders like a signal does — but attributed to the manager,
// never to a SignalSource. The rule name travels in the op's Source field, so
// read as a source it would have named a SignalSource that does not exist.
// Also the neutral attribution text itself: the speaker label a reader sees.
const OriginManager = "manager"

// Inflight is the unit currently dispatched to a runtime.
type Inflight struct {
	RunID        string `json:"runId"`
	DispatchedAt string `json:"dispatchedAt,omitempty"`
}

// RefBinding is a materialized capability binding as the Conversation recorded
// it. Present on the CONVERSATION, not looked up from the pipeline: refs are
// snapshotted, so this is what the run actually had.
type RefBinding struct {
	Mode string `json:"mode,omitempty"`
	Refs []Ref  `json:"refs,omitempty"`
}

// Names lists the bound names in order; nil-safe so call sites stay flat.
func (b *RefBinding) Names() []string {
	if b == nil {
		return nil
	}
	out := make([]string, 0, len(b.Refs))
	for _, r := range b.Refs {
		out = append(out, r.Name)
	}
	return out
}

// Provenance is the console's read of Conversation.spec.causedBy — the
// immediate parent, one hop, never the tree's ultimate root. A member's own
// causedBy may itself be set, so a client walks it one hop at a time to reach
// the uncaused root.
type Provenance struct {
	Parent string `json:"parent"`
	Entry  string `json:"entry"`
}

// ConversationBudget is the console's read of Conversation.status.budget — a
// Coordinator-rooted conversation's own resource ceiling, PER LEVEL: nesting
// never pools a budget across levels.
type ConversationBudget struct {
	MaxAgents     int32  `json:"maxAgents,omitempty"`
	MaxTurns      int32  `json:"maxTurns,omitempty"`
	Deadline      string `json:"deadline,omitempty"`
	AgentsInvoked int32  `json:"agentsInvoked,omitempty"`
	Turns         int32  `json:"turns,omitempty"`
}

// ConvView is the console's read of a Conversation.
type ConvView struct {
	Spec struct {
		ChannelRefs []Ref `json:"channelRefs,omitempty"`
		ProfileRef  Ref   `json:"profileRef"`
		PipelineRef *Ref  `json:"pipelineRef,omitempty"`
		// CorrelationID is the manager-issued correlation id this conversation
		// was opened or recurred under (api/v1alpha1's spec.correlationId).
		// OPAQUE here too — the console compares and displays it, never parses
		// it. Empty on a conversation created before the field existed.
		CorrelationID string `json:"correlationId,omitempty"`
		// CoordinatorRef: this conversation is itself a Coordinator's ROOT.
		// CausedBy: this conversation was itself INVOKED as a member. The two
		// are independent — a nested Coordinator's root carries both.
		CoordinatorRef *Ref        `json:"coordinatorRef,omitempty"`
		CausedBy       *Provenance `json:"causedBy,omitempty"`
		// Signal is what STARTED the conversation — the source and the labels
		// the adapter sent. Provenance, and the first question anybody asks of
		// an alert. Grouped on the CR because they are facts about one thing.
		Signal *struct {
			SourceRef *Ref              `json:"sourceRef,omitempty"`
			Labels    map[string]string `json:"labels,omitempty"`
			Severity  string            `json:"severity,omitempty"`
		} `json:"signal,omitempty"`
		Title string `json:"title,omitempty"`
		// OriginReader names whoever STARTED this conversation, in the opaque
		// key space of the channel they started it from — what "Mine" reads,
		// since the person who typed the request is the one case a watermark
		// rule would otherwise get wrong (api/v1alpha1's own comment on the
		// field).
		OriginReader *OriginReaderRef `json:"originReader,omitempty"`
		Toolsets     *RefBinding      `json:"toolsets,omitempty"`
		MCPConfigs   *RefBinding      `json:"mcpConfigs,omitempty"`
		Inputs       []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"inputs,omitempty"`
	} `json:"spec"`
	Status struct {
		Phase            string          `json:"phase,omitempty"`
		Threads          []ThreadBinding `json:"threads,omitempty"`
		RuntimeContextID string          `json:"runtimeContextId,omitempty"`
		SessionID        string          `json:"sessionId,omitempty"`
		RuntimePod       string          `json:"runtimePod,omitempty"`
		Inflight         *Inflight       `json:"inflight,omitempty"`
		Runs             []Run           `json:"runs,omitempty"`
		LastActivity     string          `json:"lastActivity,omitempty"`
		// Budget/EscalatedAt/CloseReason/Brief are set only on a conversation
		// that is itself a Coordinator's root (or, for CloseReason, any closed
		// one — an ordinary /close carries none).
		Budget      *ConversationBudget `json:"budget,omitempty"`
		EscalatedAt string              `json:"escalatedAt,omitempty"`
		CloseReason string              `json:"closeReason,omitempty"`
		Brief       string              `json:"brief,omitempty"`
		Conditions  []struct {
			Type    string `json:"type"`
			Status  string `json:"status"`
			Reason  string `json:"reason,omitempty"`
			Message string `json:"message,omitempty"`
		} `json:"conditions,omitempty"`
	} `json:"status"`
}

// OriginReaderRef is spec.originReader as the console reads it.
type OriginReaderRef struct {
	Channel string `json:"channel"`
	Key     string `json:"key"`
}

// ConversationView parses a cached Conversation object.
func ConversationView(obj *Object) ConvView {
	var v ConvView
	if len(obj.Spec) > 0 {
		_ = json.Unmarshal(obj.Spec, &v.Spec)
	}
	if len(obj.Status) > 0 {
		_ = json.Unmarshal(obj.Status, &v.Status)
	}
	return v
}
