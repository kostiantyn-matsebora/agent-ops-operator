// Package conversationtask is the "conv" queue's one wire vocabulary
// (async-command-bus design D-9/D-5), now one TYPED COMMAND per verb on the
// cqrs-command library: a producer (internal/httpapi's accept handlers,
// internal/controller's reconciler) builds a command value and Posts it; the
// consumer's processor Dispatches the claimed task back to the handler
// registered for that command's type — no verb field, no switch.
//
// Its own package, rather than living in internal/httpapi where the handlers
// do, because internal/controller needs to build commands too (the idle
// timer's auto-close) and internal/httpapi already imports
// internal/controller (CredentialEnvPrefix, ConditionContextContinuity) — the
// reverse import would cycle. Neither producer package depends on the other;
// both depend inward on this one.
//
// Every command's IdempotencyKey is the deterministic dedup id its producer
// derived before the conversion, byte for byte: the queue suppresses a repeat
// of one id inside its dedup window, so a retried accept never performs a
// verb twice. An empty key means "no dedup" and the library mints a unique one.
package conversationtask

import (
	"strconv"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

// Queue is the one command.Queue every command here travels on — named once
// so internal/httpapi (the accept side and the handlers) and
// internal/controller never spell "conv" as a second, driftable literal.
const Queue = command.QueueConversation

// CloseKind picks which of the three existing chat.Router close methods a
// CloseCommand's handler calls.
type CloseKind string

const (
	CloseManual         CloseKind = "manual"
	CloseAuto           CloseKind = "auto"
	CloseBudgetExceeded CloseKind = "budget-exceeded"
)

// lifeKey is the dedup tail shared by the /command/* verbs: a name is reused
// by a later conversation, and a reopened one is a new life of the same ID, so
// the id, and how many times it has been reopened, say which life a command
// was aimed at.
func lifeKey(verb, name, id string, reopens int32) string {
	return verb + ":" + name + ":" + id + ":r" + strconv.Itoa(int(reopens))
}

// CloseCommand closes one conversation. Four producers share it, told apart by
// the fields they set — the same split the handler switches on:
//
//   - the /command/* surface (Actor, ConversationID, Reopens set): a plain
//     human close;
//   - the idle timer (CloseKind == CloseAuto, IdleForMS);
//   - the budget edge (CloseKind == CloseBudgetExceeded, Reason is the digest);
//   - one node of a decomposed close cascade (CascadeMember, Reason verbatim),
//     which closes exactly Conversation, never the recursive closeWithCascade
//     the root's own command already performs.
type CloseCommand struct {
	Conversation string `json:"conversation"`
	// Root is the cascade root whose name keys ordering, so a whole subtree
	// serialises on one lane ahead of the root's own final command. Empty
	// means the conversation is its own root.
	Root string `json:"root,omitempty"`

	CloseKind CloseKind `json:"closeKind,omitempty"`
	// Reason carries CloseBudgetExceeded's digest, or a cascade member's close
	// reason (design D-7: "same reason verbatim"). A plain manual/auto close
	// needs none — the Router methods compose their own farewell text.
	Reason string `json:"reason,omitempty"`
	// IdleForMS is CloseAuto's idle window, round-tripped as milliseconds (a
	// JSON time.Duration is an opaque int64 of nanoseconds).
	IdleForMS     int64 `json:"idleForMs,omitempty"`
	CascadeMember bool  `json:"cascadeMember,omitempty"`

	// ConversationID and Reopens identify the life the /command/* caller saw,
	// for the dedup id only.
	ConversationID string `json:"conversationId,omitempty"`
	Reopens        int32  `json:"reopens,omitempty"`
	// Actor is the /command/* caller's own attribution (channel-output-only
	// design D-c). Every other producer leaves it empty, and the handler stays
	// exactly as silent for those as it always has been.
	Actor string `json:"actor,omitempty"`
}

// IdempotencyKey is the producer's own deterministic id, never one command's
// shape for every producer: a cascade member and an auto-close each have the
// id their call site always derived, and a close with neither (a budget edge,
// a hand-built one) carries none.
func (c CloseCommand) IdempotencyKey() string {
	switch {
	case c.CascadeMember:
		return "close-member:" + c.Conversation
	case c.CloseKind == CloseAuto:
		return "auto-close:" + c.Conversation
	case c.ConversationID != "" || c.Actor != "":
		// The /command/* surface always names an actor; its id is derived
		// even for a record with no ID, as it always was.
		return lifeKey("command-close", c.Conversation, c.ConversationID, c.Reopens)
	default:
		return ""
	}
}

// ExitCommand releases a conversation's runtime pod and nothing else.
type ExitCommand struct {
	Conversation string `json:"conversation"`
}

// ReopenCommand reopens a Closed conversation.
type ReopenCommand struct {
	Conversation   string `json:"conversation"`
	ConversationID string `json:"conversationId,omitempty"`
	Reopens        int32  `json:"reopens,omitempty"`
	Actor          string `json:"actor,omitempty"`
}

// IdempotencyKey is the life-scoped id of the /command/* surface.
func (c ReopenCommand) IdempotencyKey() string {
	return lifeKey("command-reopen", c.Conversation, c.ConversationID, c.Reopens)
}

// DeleteCommand deletes ONE conversation tree (leaves first, re-listed at run
// time). A delete cascade is one command per already-Closed conversation,
// deepest-first, every one keyed on the cascade root's name.
type DeleteCommand struct {
	Conversation string `json:"conversation"`
	// Root is the cascade root whose name keys ordering.
	Root string `json:"root,omitempty"`
	// ConversationID is this conversation's own ID, when one was resolved: a
	// name is reused by a later conversation, and the record's ID is new for
	// every life of a name, so a delete of the next life is never swallowed as
	// a repeat of the previous one's.
	ConversationID string `json:"conversationId,omitempty"`
	Actor          string `json:"actor,omitempty"`
}

// IdempotencyKey is "delete:<name>", plus ":<id>" once the life is known.
func (c DeleteCommand) IdempotencyKey() string {
	id := "delete:" + c.Conversation
	if c.ConversationID != "" {
		id += ":" + c.ConversationID
	}
	return id
}

// ResetContextCommand clears a conversation's runtime context.
type ResetContextCommand struct {
	Conversation   string `json:"conversation"`
	ConversationID string `json:"conversationId,omitempty"`
	Reopens        int32  `json:"reopens,omitempty"`
	Actor          string `json:"actor,omitempty"`
}

// IdempotencyKey is the life-scoped id of the /command/* surface.
func (c ResetContextCommand) IdempotencyKey() string {
	return lifeKey("command-reset-context", c.Conversation, c.ConversationID, c.Reopens)
}

// CloseCoordinatedCommand is /coordinate/close's own command: Conversation is
// the TARGET, Caller the acting conversation CloseCoordinated's widened-scope
// check resolves against — the two are only sometimes the same.
type CloseCoordinatedCommand struct {
	Conversation string `json:"conversation"`
	Caller       string `json:"caller"`
	Reason       string `json:"reason"`
}

// IdempotencyKey is one coordinated close per target.
func (c CloseCoordinatedCommand) IdempotencyKey() string {
	return "coordinate-close:" + c.Conversation
}

// EscalateCommand is /coordinate/escalate's own command: Conversation is the
// escalating conversation itself, Reason the message or digest.
type EscalateCommand struct {
	Conversation string `json:"conversation"`
	Reason       string `json:"reason"`
}

// IdempotencyKey is one escalation per conversation.
func (c EscalateCommand) IdempotencyKey() string { return "escalate:" + c.Conversation }

// RegisterKeys installs every command's ordering key on p: one conversation's
// commands run in order, different conversations in parallel. A cascade's
// members and its root share the ROOT's name, so the subtree serialises ahead
// of the root's own final command. The handlers are registered by whoever
// consumes the queue; a producer-only processor needs just these.
func RegisterKeys(p *command.Processor) error {
	for _, err := range []error{
		command.Route(p, func(c CloseCommand) string { return orSelf(c.Root, c.Conversation) }),
		command.Route(p, func(c ExitCommand) string { return c.Conversation }),
		command.Route(p, func(c ReopenCommand) string { return c.Conversation }),
		command.Route(p, func(c DeleteCommand) string { return orSelf(c.Root, c.Conversation) }),
		command.Route(p, func(c ResetContextCommand) string { return c.Conversation }),
		command.Route(p, func(c CloseCoordinatedCommand) string { return c.Conversation }),
		command.Route(p, func(c EscalateCommand) string { return c.Conversation }),
	} {
		if err != nil {
			return err
		}
	}
	return nil
}

func orSelf(root, self string) string {
	if root != "" {
		return root
	}
	return self
}
