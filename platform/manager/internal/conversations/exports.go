package conversations

import (
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler/conversationtask"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// What the composition's HTTP edge builds the conversation verbs and the
// runtime pod's work surface from, re-exported so it imports this package and
// nothing beneath it.
type (
	// Peers is how the module reaches the modules around it.
	Peers = handler.Peers
	// Outbox enqueues the module's outbound channel messages.
	Outbox = handler.Outbox

	// CloseCommand closes a conversation.
	CloseCommand = conversationtask.CloseCommand
	// ReopenCommand reopens a closed conversation.
	ReopenCommand = conversationtask.ReopenCommand
	// DeleteCommand deletes a conversation.
	DeleteCommand = conversationtask.DeleteCommand
	// ResetContextCommand clears a conversation's runtime context.
	ResetContextCommand = conversationtask.ResetContextCommand
)

// Queue is the bus queue the conversation verbs are posted on.
const Queue = conversationtask.Queue

// NewOutbox builds the outbox over the module's peers.
func NewOutbox(p Peers) *Outbox { return handler.NewOutbox(p) }

// CascadeOrder is the order a delete cascade removes a root and its descendants.
func CascadeOrder(rootID, rootName string, descendants []state.ConversationRecord) []string {
	return conversationtask.CascadeOrder(rootID, rootName, descendants)
}

// CloseCascade is the close of a root and every live descendant, final last.
func CloseCascade(rootID, rootName, reason string, descendants []state.ConversationRecord, final any) []any {
	return conversationtask.CloseCascade(rootID, rootName, reason, descendants, final)
}
