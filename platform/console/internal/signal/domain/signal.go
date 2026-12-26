// Package domain holds the rules of the console signal adapter over plain data:
// what a chat signal must carry, and what makes a request unroutable. It does
// no I/O.
package domain

import (
	"strconv"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/signal/contract"
)

// KindChat is the signal kind a person's typed message is.
const KindChat = "chat"

// Reserved labels a chat signal carries. Without the channel label the reply
// has nowhere to go and the manager refuses the signal, so none is built
// without it.
const (
	LabelChannel = "agentops.dev/channel"
	LabelSender  = "agentops.dev/sender"
)

// Signal is one chat signal ready to post.
type Signal struct {
	// InitiationID is the correlation key. For a start it is minted or supplied;
	// for a reply it is the conversation's correlationId, verbatim.
	InitiationID string
	// ConversationID addresses an existing conversation by its system identity.
	// Empty on a start.
	ConversationID string
	// SignalID names ONE message, stable across a re-send of it, never the many
	// messages a conversation shares. Empty on a start.
	SignalID string
	Payload  string
	// Reader is opaque, and only so the manager can mark the message read for
	// the person who typed it.
	Reader string
	Labels map[string]string
}

// NewStart builds the signal that opens a conversation. mint supplies the
// initiation id when the request carries none. signalID names this one
// message (ADP-9: every signal carries one).
func NewStart(req contract.StartRequest, mint func() string, signalID string) (Signal, error) {
	if req.Channel == "" {
		return Signal{}, contract.ErrNoChannel
	}
	id := req.InitiationID
	if id == "" {
		id = mint()
	}
	return Signal{InitiationID: id, SignalID: signalID, Payload: req.Task, Reader: req.Reader, Labels: labels(req.Channel, req.Sender)}, nil
}

// NewReply builds the signal that continues a conversation. The correlation id
// is carried as the initiation id unchanged, and the conversation's own id as
// conversationId, so the reply lands in THAT conversation.
func NewReply(req contract.ReplyRequest, signalID string) (Signal, error) {
	if req.Channel == "" {
		return Signal{}, contract.ErrNoChannel
	}
	if req.CorrelationID == "" || req.ConversationID == "" {
		return Signal{}, contract.ErrNoCorrelation
	}
	return Signal{
		InitiationID:   req.CorrelationID,
		ConversationID: req.ConversationID,
		SignalID:       signalID,
		Payload:        req.Text,
		Reader:         req.Reader,
		Labels:         labels(req.Channel, req.Sender),
	}, nil
}

func labels(channel, sender string) map[string]string {
	return map[string]string{LabelChannel: channel, LabelSender: sender}
}

// FreshInitiationID mints an initiation id for a brand-new request: the request
// is its own aggregation unit, by construction.
func FreshInitiationID(now time.Time) string {
	return "console-" + strconv.FormatInt(now.UnixNano(), 36)
}

// FreshSignalID mints a per-message id for a start or a reply, distinct from
// the conversation-wide correlation id a reply's initiation id carries.
func FreshSignalID(now time.Time) string {
	return "console-msg-" + strconv.FormatInt(now.UnixNano(), 36)
}
