package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// InputType classifies a work unit.
// +kubebuilder:validation:Enum=task;alert;reply;recurrence;job
type InputType string

const (
	InputTask       InputType = "task"
	InputAlert      InputType = "alert"
	InputReply      InputType = "reply"
	InputRecurrence InputType = "recurrence"
	InputJob        InputType = "job"
)

// Severity is a signal's own urgency rating, a closed vocabulary distinct
// from any adapter's own "severity" label. Absent means unrated — the only
// state a signal carried before this field existed.
// +kubebuilder:validation:Enum=critical;error;warning;info
type Severity string

const (
	SeverityCritical Severity = "critical"
	SeverityError    Severity = "error"
	SeverityWarning  Severity = "warning"
	SeverityInfo     Severity = "info"
)

// OriginKind says HOW an input reached the manager. There are four doors: a
// signal through a claimed SignalSource, a channel the user is already looking
// at, a coordinated conversation crossing a `causedBy` edge, or the manager
// itself appending one under a rule of its own. (`POST /task` was a door once;
// it is gone.)
// +kubebuilder:validation:Enum=signal;channel;member;manager
type OriginKind string

const (
	// OriginSignal: the input arrived through /signal/inbound on a
	// SignalSource. Name is that source.
	OriginSignal OriginKind = "signal"
	// OriginChannel: the input was typed into a channel — a command or a thread
	// reply. Name is that channel.
	OriginChannel OriginKind = "channel"
	// OriginMember: the input crossed a `causedBy` edge between a coordinated
	// conversation and its immediate parent (coordination-loop) — either a
	// task an `invoke` handed down, or a member's result routed back up. Name
	// is the CONVERSATION on the other side of that edge, and Entry is the
	// `agents[]` entry name the edge was invoked through.
	OriginMember OriginKind = "member"
	// OriginManager: the manager itself appended the input, under a rule of its
	// own — nobody typed it, no signal carried it, no edge was crossed. Name is
	// the RULE that produced it. Today the only rule is `move-per-turn`: the
	// corrective input a Coordinator root receives after a successful turn that
	// made no move (coordination-loop). It is recorded like every other origin
	// and delivered to every bound channel, attributed to the manager, and it
	// is never a person's message — a turn that answers it with prose alone is
	// still a turn without a move.
	OriginManager OriginKind = "manager"
)

// SignalProvenance is the originating signal, kept for attribution.
//
// ONE STANZA rather than a scatter of `signal`-prefixed fields on the spec:
// these are facts about the SAME thing, and grouping them is what makes room
// for the next one without widening the object's top level again.
type SignalProvenance struct {
	// SourceRef is the SignalSource this conversation came from.
	// +optional
	SourceRef *ObjectRef `json:"sourceRef,omitempty"`

	// Labels are the signal's own context, as the adapter sent them — opaque
	// attribution only, rendered on signal cards. They feed no routing
	// decision: the manager routes purely by CorrelationID/InitiationID
	// equality, never by a label.
	//
	// BOUNDED at MaxSignalLabels. A Conversation is long-lived where the
	// ConversationInput that used to hold these was not, and an adapter's label
	// set is its own business — an unbounded map on a durable object is an etcd
	// cost nobody chose.
	// +optional
	Labels map[string]string `json:"labels,omitempty"`

	// Severity is the originating signal's own severity rating, written once
	// at creation from the signal that opened the conversation and never
	// rewritten by a later recurrence. Omitted wherever that signal carried
	// none.
	// +optional
	Severity Severity `json:"severity,omitempty"`
}

// MaxSignalLabels bounds SignalProvenance.Labels. Comfortably above what the
// shipped adapters send (k8s-events sends eight) and below anything that makes
// a conversation object expensive.
const MaxSignalLabels = 32

// InputOrigin records where one input came from. MATERIALIZED state, written at
// creation and never set by hand.
//
// It exists because provenance was previously an accident: `JobName` recorded
// the source for `kind: job` and dropped it for every other kind, so a
// conversation could not say what started it. It replaces that field.
//
// The conversation's PIPELINE is deliberately NOT here. Conversations carry no
// pipelineRef; the route is inferred from the materialized bindings
// (chat.PipelineForConversation) and left blank when ambiguous. What is stored
// is only what cannot be derived afterwards.
type InputOrigin struct {
	Kind OriginKind `json:"kind"`
	// Name is the SignalSource or Channel the input came from, or — for
	// OriginMember — the conversation on the other side of the `causedBy`
	// edge this input crossed, or — for OriginManager — the rule that wrote
	// it (`move-per-turn`).
	// +optional
	Name string `json:"name,omitempty"`
	// Entry is the parent Coordinator's `agents[]` entry name the edge was
	// invoked through. Set only for OriginMember, on both directions of the
	// edge: the task `invoke` handed down, and the result routed back up.
	// +optional
	Entry string `json:"entry,omitempty"`
	// SignalKind is the originating signal's lane (alert | job | task | chat)
	// for `signal` origins, empty otherwise. It says whether a PERSON typed
	// this input — which decides how it is rendered on the surfaces that did
	// not show it (somebody's words, or the event that opened the conversation).
	// It does NOT decide whether it is delivered: that is per destination, read
	// off the origin SURFACE.
	// +optional
	SignalKind string `json:"signalKind,omitempty"`
	// Sender is the transport-side identity that typed this input, when the
	// serving adapter supplied one. Attribution, never authority: nothing is
	// resolved through it and no permission reads it.
	//
	// It is recorded because a person's message is now delivered to every OTHER
	// bound surface, and reconciliation composes that delivery from the
	// conversation alone. An in-memory sender would leave the same message
	// attributed on the fast path and anonymous when re-derived after a
	// restart — the same class of bug the delivery markers on runs fixed.
	// A chat signal carries the same fact in its labels
	// (LabelChatSender); this is where the CHANNEL lane keeps it.
	// +optional
	Sender string `json:"sender,omitempty"`
}

// SignalKindChat is the chat lane's name on InputOrigin.SignalKind — a person
// typing on a surface, as opposed to an alert, a job tick or a posted task.
const SignalKindChat = "chat"

// Reserved labels a chat signal carries into a conversation. Declared here
// because the DELIVERY rule reads the channel one: it names the SURFACE a
// message was typed on, and that surface is the one destination the message is
// not delivered to. /signal/inbound refuses a chat signal without it.
const (
	LabelChatChannel = "agentops.dev/channel"
	LabelChatSender  = "agentops.dev/sender"
	// LabelChatMessage is the transport's OWN handle for the message that
	// arrived, set by the adapter that normalized it. OPAQUE everywhere in the
	// manager: stored and handed back unaltered, never parsed, compared or
	// constructed. It lets a reply say WHICH message it answers.
	LabelChatMessage = "agentops.dev/message"
)

// LabelCausedBy indexes a member conversation by its immediate parent's name —
// the same fact `spec.causedBy.parent` carries, mirrored onto a label so the
// close cascade (coordination-loop) can list one parent's direct members with
// `client.MatchingLabels` rather than scanning every conversation in the
// namespace. Set once at creation, alongside `spec.causedBy`, and never
// changed — exactly like the field it mirrors.
const LabelCausedBy = "agentops.dev/caused-by"

// LabelNameBase names a conversation's own word-chain base name —
// "<kind>-<words>", with no numeric collision suffix — so a later creation
// for the same base can find every prior conversation sharing it with one
// exact-match List (`client.MatchingLabels`), rather than scanning the
// namespace or guessing names one Create attempt at a time
// (readable-conversation-names). Set once at creation and never changed,
// exactly like LabelCausedBy.
const LabelNameBase = "agentops.dev/name-base"

// InputItem is one queued work unit. Payload is inline OR referenced via
// PayloadRef (a ConversationInput object) for large payloads.
type InputItem struct {
	// ID identifies this input within the conversation — the id
	// status.runs[].inputIds echoes once the input is worked.
	// +kubebuilder:validation:MinLength=1
	ID   string    `json:"id"`
	Type InputType `json:"type"`
	// Payload is the input's text, inline. Empty when PayloadRef carries it
	// out-of-line instead.
	// +optional
	Payload string `json:"payload,omitempty"`
	// +optional
	PayloadRef *ObjectRef `json:"payloadRef,omitempty"`
	// Agent is DEPRECATED and no longer written. It carried the per-message
	// agent override of the retired `/<pipeline>:<agent>` addressing form,
	// which let whoever typed it select an agent definition the WIRING never
	// declared. A Pipeline names one profile and a profile names one agent, so
	// the agent is already fully determined by the wiring.
	//
	// Dispatch still READS it for one release, so inputs already queued when
	// the manager restarts dispatch to the agent they were parsed with. Same
	// posture as the retired `sessionId` dual-read; removing the field is a
	// later change.
	//
	// Deprecated: nothing sets this. Do not add a writer.
	// +optional
	Agent string `json:"agent,omitempty"`
	// Origin is where this input came from. Absent on inputs created before
	// provenance existed — and an absent origin means NOT POSTED to bound
	// channels, so upgrading cannot fill open threads with history.
	// +optional
	Origin *InputOrigin `json:"origin,omitempty"`
	// ReceivedAt is when the manager accepted this input into the queue.
	// +optional
	ReceivedAt metav1.Time `json:"receivedAt,omitempty"`
}

// OriginSurface names the CHANNEL this input was typed on, or "" when no
// surface displayed it (an alert, a job tick, a task a machine posted).
//
// ONE resolution for both lanes, because two would drift: a channel origin
// names its channel, and a chat signal carries the surface in its labels. The
// labels come from the input's ConversationInput, so the caller passes them in
// — nothing here reads the API.
func (i *InputItem) OriginSurface(labels map[string]string) string {
	if i.Origin == nil {
		return ""
	}
	switch i.Origin.Kind {
	case OriginChannel:
		return i.Origin.Name
	case OriginSignal:
		return labels[LabelChatChannel]
	case OriginMember, OriginManager:
		return ""
	}
	return ""
}

// OriginSender is the identity that typed this input, from whichever lane
// carried it, or "" when nobody is named.
func (i *InputItem) OriginSender(labels map[string]string) string {
	if i.Origin != nil && i.Origin.Sender != "" {
		return i.Origin.Sender
	}
	return labels[LabelChatSender]
}

// TypedByAPerson reports whether somebody wrote this input, as opposed to an
// event that opened it. It decides how a delivery is RENDERED — somebody's
// words carry their attribution, an event is a card — and nothing else.
func (i *InputItem) TypedByAPerson() bool {
	if i.Origin == nil {
		return false
	}
	return i.Origin.Kind == OriginChannel || i.Origin.SignalKind == SignalKindChat
}

// DeliverTo answers the ONE delivery question, per DESTINATION: does this bound
// channel still owe its readers this message?
//
// "Already seen" is a fact about a SURFACE, never about a message. A message
// typed on surface A was displayed by A as it was typed, and is new to every
// other bound channel. The rule this replaced decided once, from the origin
// KIND, and so withheld a person's words from channels that had never shown
// them — the console's own composer message among them.
//
// Whether the origin surface displayed it is a fact about its TRANSPORT, not
// about the message: a chat app echoes what you typed, a viewer that renders
// only what it is sent does not. The caller supplies that as originEchoes,
// read off the serving ChannelAdapter.
//
// An input with NO origin is delivered nowhere. It predates provenance, cannot
// be told from an alert, and its event was delivered long ago — so an upgrade
// cannot fill every open thread with history.
func (i *InputItem) DeliverTo(channel, originSurface string, originEchoes bool) bool {
	if i.Origin == nil {
		return false
	}
	return channel != originSurface || !originEchoes
}

// Provenance names the conversation that invoked this one as a coordinated
// MEMBER, and the entry it was invoked through.
//
// Parent is the IMMEDIATE parent — one hop, never the tree's ultimate root.
// A member may itself be a Coordinator's root for its own members, so
// walking to the uncaused root means following Parent one link at a time,
// never reading it as already resolved.
type Provenance struct {
	// Parent is the parent conversation's name (same namespace).
	// +kubebuilder:validation:MinLength=1
	Parent string `json:"parent"`
	// Entry is the name of the parent Coordinator's `agents[]` entry this
	// conversation was invoked through.
	// +kubebuilder:validation:MinLength=1
	Entry string `json:"entry"`
}
