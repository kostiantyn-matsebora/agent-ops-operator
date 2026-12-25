package handler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/log"

	conversations "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// errReasonRequired refuses a coordinator's close that names no reason.
var errReasonRequired = errors.New("a coordinator's close requires a reason")

// CloseCoordinated is the manager's half of the MCP `close(conversation,
// reason)` verb, run as the one task /coordinate/close accepts. The caller is
// re-read fresh by name — a task runs some time after accept, so it trusts
// nothing about either conversation beyond the two names its payload carries.
//
// THE SCOPE CHECK RUNS BEFORE ANY OF THE CASCADE IS ENQUEUED. It gates the whole
// subtree, not just the target, so the cascade is only sent to the conversations
// contract once the caller is confirmed to act within its reach — never ahead of
// it, or an unauthorized close would close live descendants before its own
// refusal.
func (v *Verbs) CloseCoordinated(ctx context.Context, c contract.CloseCoordinated) (contract.CoordinatedClosed, error) {
	caller, err := v.conversation(ctx, c.Caller)
	if err != nil {
		return contract.CoordinatedClosed{}, codeForTask(err)
	}
	return contract.CoordinatedClosed{}, codeForTask(v.closeCoordinated(ctx, caller, c.Conversation, c.Reason))
}

// closeCoordinated: a reason is required, and the target must be the caller
// itself, a conversation it directly caused (ONE HOP — a deeper descendant is
// refused naming it out of scope; reaching one means asking the direct member to
// close it, whose own close cascades in turn), OR — only when the caller
// RESOLVES to a Coordinator — any OTHER open, uncaused root of that SAME
// Coordinator, EXCEPT one a person started, refused regardless of how long it
// has sat open: a person's own request is never auto-closed by the widened
// reach, only by that person, a direct cascade from their own conversation, or
// an operator.
func (v *Verbs) closeCoordinated(ctx context.Context, caller *state.ConversationRecord, targetName, reason string) error {
	if reason == "" {
		return errReasonRequired
	}
	if targetName == caller.Name {
		if domain.RefusesSelfClose(linkOf(caller), isHumanInitiated(caller)) {
			return contract.ErrCannotCloseHumanRoot
		}
		return v.closeConversation(ctx, caller.Name, reason, true)
	}
	target, err := v.conversation(ctx, targetName)
	if err != nil {
		return state.IgnoreNotFound(err)
	}
	if !target.Live() {
		// A deletion-marked target is not a live match — already departing, so a
		// close on it is a no-op, same as a target already gone.
		return nil
	}
	if err := v.authorizeClose(ctx, caller, target); err != nil {
		return err
	}
	return v.closeConversation(ctx, target.Name, reason, true)
}

// authorizeClose is the scope check of a close aimed at someone else: a direct
// member of the caller, or — widened — an open uncaused root of the Coordinator
// the caller acts for that a person did not start.
func (v *Verbs) authorizeClose(ctx context.Context, caller, target *state.ConversationRecord) error {
	link := linkOf(target)
	if domain.IsDirectMember(link, caller.ID) {
		return nil
	}
	if link.Caused || link.CoordinatorRef == "" {
		return contract.ErrOutOfScope // a member is never a target of the widened reach
	}
	scope, err := v.resolveActing(ctx, caller)
	if err != nil {
		return err
	}
	if !domain.IsOwnCoordinatorSiblingRoot(link, scope) {
		return contract.ErrOutOfScope
	}
	if isHumanInitiated(target) {
		return contract.ErrCannotCloseHumanRoot
	}
	return nil
}

// Escalate is the MCP `escalate(message)` verb, and the one path every budget
// edge takes (maxAgents at invoke, maxTurns after a run, deadline on reconcile).
// It re-reads the conversation by name, so a task or a budget edge always acts on
// it as it stands.
func (v *Verbs) Escalate(ctx context.Context, c contract.Escalate) (contract.Escalated, error) {
	conv, err := v.conversation(ctx, c.Conversation)
	if err != nil {
		return contract.Escalated{}, codeForTask(err)
	}
	return contract.Escalated{}, codeForTask(v.escalate(ctx, conv, c.Reason))
}

// escalate: an UNCAUSED conversation already has its channels bound — at
// creation, same as a Pipeline's — so escalating binds nothing. It stamps
// `status.escalatedAt` so the agent's decision is recorded and the thread is
// handed to a person; it closes nothing, a root stays open and its members stay
// alive and idle, so the next root input resets the budget and the root can
// re-task them. It posts the digest once per budget window.
//
// A CAUSED one opens no thread at all — it closes, with its subtree, with message
// as its reason and its result, which reaches its OWN parent as an ordinary
// member-result input, bubbling one hop at a time until a call reaches the
// uncaused root. The cascade matters: a member MAY ITSELF BE A ROOT, a
// conversation carrying both `causedBy` and its own `coordinatorRef` with live
// `agents[]` invocations, and closing it with no cascade would orphan its own
// sub-members the moment it escalated itself.
func (v *Verbs) escalate(ctx context.Context, conv *state.ConversationRecord, message string) error {
	if domain.EscalationOf(linkOf(conv)) == domain.EscalateToParent {
		if err := v.closeConversation(ctx, conv.Name, message, true); err != nil {
			return err
		}
		return v.bubbleToParent(ctx, conv, message)
	}
	if conv.EscalatedThisWindow() {
		return nil // already escalated since the last root input: no replayed digest
	}
	now := time.Now()
	return state.Patch(ctx, v.Conversations, conv, func(rec *state.ConversationRecord) {
		rec.EscalatedAt = &now
		rec.EscalationMessage = domain.Bounded(message, domain.MaxEscalationMessage)
	})
}

// bubbleToParent routes the escalating member's message onto its immediate
// PARENT, one hop, never the tree's ultimate root. A provenance that names the
// member itself is a bug, never fed back: a conversation must never receive its
// own output.
func (v *Verbs) bubbleToParent(ctx context.Context, conv *state.ConversationRecord, message string) error {
	link := linkOf(conv)
	if link.ParentID == conv.ID {
		return nil
	}
	return v.appendInput(ctx, conversations.AppendInput{
		ConversationID: link.ParentID,
		InputID:        domain.MemberEscalationInputID(conv.ID),
		Payload:        message,
		From:           conv.Name,
		Entry:          link.Entry,
	})
}

// StampMove records on the CALLER's inflight run that the verb just accepted was
// a move — `status.inflight.moved`. Called only after a verb was accepted: a
// refused verb reached nothing, so it records nothing. A caller with no inflight
// run (a verb from a pod with no unit) stamps nothing, since nothing was
// dispatched and nothing will be judged.
//
// Its own optimistic-locked patch, re-read and retried on conflict, because a
// `/work/done` racing the last verb would otherwise clear the entry under an
// unconditioned merge and lose the mark — a lost mark reads as a false miss. The
// verb itself already happened, so a stamp that still fails is logged and never
// fails the verb.
func (v *Verbs) StampMove(ctx context.Context, c contract.StampMove) (contract.MoveStamped, error) {
	if err := v.tryStampMove(ctx, c.Conversation); err != nil {
		log.FromContext(ctx).Info("recording a move on the caller's inflight run",
			"conversation", c.Conversation, "error", err.Error())
	}
	return contract.MoveStamped{}, nil
}

func (v *Verbs) tryStampMove(ctx context.Context, callerName string) error {
	_, err := state.Mutate(ctx, v.Conversations, state.Key(callerName), func(c *state.ConversationRecord) error {
		if c.Inflight != nil {
			c.Inflight.Moved = true
		}
		return nil
	})
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return fmt.Errorf("stamp move on %s: %w", callerName, err)
	}
	return nil
}
