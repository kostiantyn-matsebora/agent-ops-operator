// Package contract is what the console signal adapter offers another component:
// the one door through which a person's typed message becomes a signal. It is
// the only package of the component another component may import.
package contract

import (
	"context"
	"errors"
)

// StartRequest opens a new conversation.
type StartRequest struct {
	// Channel is the console Channel a reply travels back through.
	Channel string
	Sender  string
	// Reader is the opaque per-person key, empty when no salt is projected.
	Reader string
	// Task is the message text.
	Task string
	// InitiationID is the request's own aggregation unit. Empty mints a fresh
	// one, which is the contract's "minted" case; a caller never invents one to
	// continue a conversation, it sends a Reply.
	InitiationID string
}

// StartResult is what the manager said about a start. DropReason is the
// manager's explanation when the source is not claimed, which the UI shows
// instead of a generic error: nothing failed, the system says what is missing.
type StartResult struct {
	DropReason string
}

// ReplyRequest routes a typed message to an existing conversation.
type ReplyRequest struct {
	Channel string
	// CorrelationID is the conversation's own correlationId. It is carried as
	// the signal's initiationId VERBATIM: the adapter never mints, derives or
	// alters one for a reply.
	CorrelationID string
	// ConversationID is the conversation's system identity, so the manager
	// addresses THAT conversation rather than opening another under the same
	// correlationId.
	ConversationID string
	Sender         string
	Reader         string
	Text           string
}

// Submitter posts signals as the console's signal identity. It applies no
// dedup, no cooldown and no grouping: two identical messages are two signals.
type Submitter interface {
	// Available reports whether a signal identity is held.
	Available() bool
	// Source names the SignalSource the console originates from, or "".
	Source() string
	Start(ctx context.Context, req StartRequest) (StartResult, error)
	Reply(ctx context.Context, req ReplyRequest) error
}

var (
	// ErrNoIdentity is returned when the console holds no signal identity.
	ErrNoIdentity = errors.New("this console holds no signal identity: declare a SignalAdapter with " +
		"servedBy pointing at this ChannelAdapter, and set SIGNAL_SOURCE_NAME")
	// ErrNoChannel is returned when no console Channel is served.
	ErrNoChannel = errors.New("no console Channel is served, so a reply would have nowhere to go")
	// ErrNoCorrelation is returned for a conversation that predates correlation
	// ids, so a reply cannot be routed to it.
	ErrNoCorrelation = errors.New("this conversation predates correlation ids, so a reply cannot be routed to it")
	// ErrNotFound is the manager's 404: it knows no such source or conversation.
	ErrNotFound = errors.New("the manager does not know that source or conversation")
	// ErrManagerTooOld is COMPAT-7's hold-back: no /signal/* response has yet
	// named contract 2.7.0 or later, so a reply carrying conversationId would
	// open a fresh conversation instead of joining the one named.
	ErrManagerTooOld = errors.New("the manager has not reported signal contract 2.7.0 or later, so the reply is held back")
	// ErrConflict is the manager's 409: the conversation predates correlation
	// ids, so there is nothing to attach the reply to.
	ErrConflict = errors.New("the manager refused the signal as conflicting with the conversation's state")
)
