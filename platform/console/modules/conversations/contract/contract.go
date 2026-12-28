// Package contract is what the conversations module offers another component:
// plain data and the narrow interfaces through which the console channel adapter
// hands it an op and the console's own routes act on a conversation. It is the
// only package of the module another component may import.
package contract

import (
	"context"
	"errors"
)

// Op kinds the channel adapter hands over.
const (
	OpEnsureTopic        = "ensure-topic"
	OpSend               = "send"
	OpCloseTopic         = "close-topic"
	OpDeleteConversation = "delete-conversation"
)

// Op is one outbound operation the manager addressed to the console channel,
// as plain data. The module decides what each kind does to its transcripts.
type Op struct {
	ID           string
	Channel      string
	Conversation string
	Kind         string
	// ThreadID is nil for an op that names no thread; a send then lands on the
	// channel's general feed.
	ThreadID *string
	// Message is set on send and delete-conversation.
	Message *OpMessage
}

// OpMessage is one SEMANTIC message: the manager composes meaning and the
// console renders it, so every field stays structured.
type OpMessage struct {
	Kind       string
	Body       string
	Pipeline   string
	Source     string
	Title      string
	Labels     map[string]string
	Severity   string
	InputRef   string
	OriginKind string
	Origin     string
	Sender     string
	Status     string
	Level      string
	Choices    []OpChoice
	InReplyTo  string
}

// OpChoice is one offered action.
type OpChoice struct {
	Label   string `json:"label"`
	Command string `json:"command"`
}

// OpReceiver is how the channel adapter hands the module what it received.
// ReceiveOp must be idempotent by Op.ID: the manager may offer an op more than
// once. A returned error is logged by the adapter, which still acknowledges the
// op, since the manager keeps nothing to redeliver and a replay would fail the
// same way.
type OpReceiver interface {
	ReceiveOp(ctx context.Context, op Op) error
	// NoteVocabularyRevision tells the module the manager's vocabulary revision
	// the stream last reported, so it can wake its subscribers on a change.
	NoteVocabularyRevision(revision string)
}

// Command actions the module sends to the manager's command surface.
const (
	ActionClose        = "close"
	ActionReopen       = "reopen"
	ActionDelete       = "delete"
	ActionResetContext = "reset-context"
)

// ReadMark is one read or unread mark.
type ReadMark struct {
	Conversation string
	Channel      string
	ReadAt       string
	// Reader is the OPAQUE per-person key, empty for the channel-wide mark.
	Reader string
	// Rewind marks the conversation unread instead of advancing the watermark.
	Rewind bool
}

// ReadOutcome is the manager's verdict on one ReadMark.
type ReadOutcome struct {
	Conversation string
	Channel      string
	Reader       string
	Outcome      string
	Reason       string
}

// Commander acts on conversations through the manager's command surface. Every
// call carries the actor the console attributes it to; an empty actor is
// refused with ErrNoActor before any call is made.
type Commander interface {
	// Available reports whether the command credential has reached this pod.
	Available() bool
	Act(ctx context.Context, action, conversation, actor string) error
	MarkRead(ctx context.Context, actor string, marks []ReadMark) ([]ReadOutcome, error)
}

var (
	// ErrNoActor is returned when a command carries no attributable identity.
	ErrNoActor = errors.New("a command needs an actor: the request carries no identity to attribute it to")
	// ErrNoCommandCredential is returned when this console holds no command
	// credential, so every command is unavailable while every read still serves.
	ErrNoCommandCredential = errors.New("this console holds no command credential yet")
	// ErrUnknownAction is returned for an action outside the four above.
	ErrUnknownAction = errors.New("unknown conversation action")
)
