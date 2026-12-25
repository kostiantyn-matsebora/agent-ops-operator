// Package contract is what the conversations module accepts and answers to
// the modules around it: the command that opens or reuses a conversation for
// a signal, the backlog question, and the command that delivers an addressed
// reply. It carries plain data — no CRD type, no client (manager-modulith
// design D4). Only the part another module needs is here; the module's own
// verbs arrive with the module (section 10).
package contract

// Claimant kinds, the two wiring kinds a conversation can originate from.
const (
	ClaimantPipeline    = "Pipeline"
	ClaimantCoordinator = "Coordinator"
)

// Claimant names the Pipeline or Coordinator a conversation opens for.
type Claimant struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// OriginatingSignal is the plain data of the admitted signal a conversation is
// opened for, or an input is routed onto: what it says, where it came from and
// who sent it.
type OriginatingSignal struct {
	// Name is the stored Signal's own name; the delivered input is named for it
	// and the claimant, so a repeated Originate appends nothing twice.
	Name string `json:"name"`
	// SourceRef is the SignalSource it arrived on.
	SourceRef string `json:"sourceRef"`
	// InitiationID is the sender's correlation id; an open conversation whose
	// correlation id equals it, from the same claimant, is reused.
	InitiationID string            `json:"initiationId"`
	Kind         string            `json:"kind"`
	Title        string            `json:"title,omitempty"`
	Severity     string            `json:"severity,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	// Reader is the opaque key of the person who sent it, for the read mark.
	Reader  string `json:"reader,omitempty"`
	Payload string `json:"payload,omitempty"`
}

// Originate routes one signal to one claimant: it reuses an open conversation
// the claimant already originated for the signal's initiation id, or creates
// one, then queues the signal's message on it. It is idempotent end to end, so
// a repeated pass — after a crash between the create and the status write —
// finds what it made.
//
// The backlog ceiling is the conversations module's own: a create the pending
// backlog refuses answers OutcomeRefusedFull and leaves nothing behind.
type Originate struct {
	Signal   OriginatingSignal `json:"signal"`
	Claimant Claimant          `json:"claimant"`
}

// The outcomes of an Originate.
const (
	// OutcomeCreated: a new conversation was opened and the message queued.
	OutcomeCreated = "created"
	// OutcomeReused: an open conversation of this claimant took the message.
	OutcomeReused = "reused"
	// OutcomeRefusedFull: the pending backlog is full; nothing was created.
	OutcomeRefusedFull = "refused-full"
)

// OriginateResult says what an Originate did and onto which conversation.
type OriginateResult struct {
	Outcome string `json:"outcome"`
	// Conversation is the conversation's name, empty when refused.
	Conversation string `json:"conversation,omitempty"`
}

// BacklogQuery asks whether the pending-conversation backlog has reached its
// bound. A chat signal is declined at once on a full backlog, before any
// claimant is snapshotted, so the signals module needs the fact itself.
type BacklogQuery struct{}

// Backlog answers a BacklogQuery.
type Backlog struct {
	Full bool `json:"full"`
}

// The reasons a reply can be refused, the Signal's own status.reason
// (signal-adapter-contract's validation table, plus coordination-loop's
// self-input guard). An empty reason means the reply was delivered.
const (
	ReplyDropConversationUnknown = "conversation_unknown"
	ReplyDropCorrelationMismatch = "correlation_mismatch"
	ReplyDropConversationClosed  = "conversation_closed"
	ReplyDropChannelNotBound     = "channel_not_bound"
	ReplyDropSelfInput           = "self_input"
)

// DeliverReply appends a chat reply to an EXISTING conversation addressed by
// its id, applying the contract's validation steps in order, telling the
// labelled surface when the conversation is closed, and delivering the reply
// as a channel-inbound reply would. No claim, no Ready check, no cooldown.
type DeliverReply struct {
	ConversationID string `json:"conversationId"`
	InitiationID   string `json:"initiationId"`
	// Channel is the Channel the reply arrived on.
	Channel string `json:"channel"`
	Payload string `json:"payload"`
	Sender  string `json:"sender,omitempty"`
}

// ReplyResult says how a DeliverReply ended.
type ReplyResult struct {
	// Reason is empty when the reply was delivered, else one ReplyDrop*.
	Reason string `json:"reason,omitempty"`
	// Conversation is the addressed conversation's name, when it resolved.
	Conversation string `json:"conversation,omitempty"`
	// Performed is true when the reply was a command (/close, /exit) the
	// conversation acted on rather than a message it queued.
	Performed bool `json:"performed,omitempty"`
}
