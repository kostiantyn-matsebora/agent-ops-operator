// The "conv" queue's handlers (async-command-bus, task 5.2/5.3/5.5/5.6): the
// PROCESS half of every verb accept.go enqueues, and of the verb
// internal/controller's reconciler enqueues directly (task 5.4). Each is
// registered on the conversation processor (ConversationProcessor), whose
// Dispatch cmd/manager hands to a consumer.Pool: it runs on whichever replica
// next claims the task — never gated on leader election, unlike the
// chat/signal reconcilers these verbs used to run inside.
//
// Every verb below is a thin call into a chat.Router/Server method that
// already existed before this change — close, exit, reopen, reset-context —
// and is UNCHANGED by it (the coordinator verbs, CloseCoordinated and Escalate,
// are the coordination module's own): this file only moves
// WHEN they run, never WHAT they do. The one exception is CloseCommand's own
// CascadeMember branch, which calls the NEW CloseConversationReason rather
// than a recursive Router method — see that field's own doc comment
// (internal/conversationtask.CloseCommand). See accept.go's package doc for which verb
// gets which Key and which close-shaped verb's cascade is decomposed per
// design D-7 (task 5.3) versus left wholesale (plain chat `/close`).
package handler

import (
	"context"
	"errors"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/log"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/consumer"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler/conversationtask"
	coordinationcontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// emitCommandActivity records a /command/* verb's attribution (design D-c of
// channel-output-only): the activity event the command emits, and the log
// line beside it. A no-op when actor is empty — every OTHER producer of a
// "conv" task (a typed chat /close, the idle timer, a budget edge) leaves
// Payload.Actor unset, and this is the one place that distinction matters,
// since those must stay exactly as silent here as they always have been.
func (s *Work) emitCommandActivity(ctx context.Context, kind, conversation, actor string) {
	if actor == "" {
		return
	}
	s.Activity.Emit(activity.Event{
		Kind:         kind,
		From:         activity.Node(activity.NodeManager, activity.NodeManager),
		To:           activity.Node(activity.NodeConversation, conversation),
		Conversation: conversation,
		Data:         map[string]string{fieldActor: actor},
	})
	log.FromContext(ctx).Info("command applied", "kind", kind, "conversation", conversation, "actor", actor)
}

// RegisterVerbs registers every conversation verb on the shared command
// processor: the "conv" queue's consumer dispatches them, and every producer
// (the /command/* and /coordinate/* accept handlers, the reconcilers) Posts
// to it.
func (s *Work) RegisterVerbs(p *command.Processor) error {
	return errors.Join(
		registerHandler(p, s.taskClose),
		registerHandler(p, s.taskExit),
		registerHandler(p, s.taskReopen),
		registerHandler(p, s.taskDelete),
		registerHandler(p, s.taskResetContext),
		conversationtask.RegisterKeys(p),
	)
}

// registerHandler registers an async verb's handler under its command type,
// KEEPING the invocation context: it is the consumer's per-task timeout and
// lease, which the handler's Router calls must run under (RegisterWithContext,
// never the pure Register). The handlers report only an error, so the result
// is empty.
func registerHandler[C any](p *command.Processor, h func(context.Context, C) error) error {
	return command.RegisterWithContext(p, func(ctx context.Context, c C) (struct{}, error) {
		return struct{}{}, h(ctx, c)
	})
}

// escalateBudgetExceeded is handleWorkDone's budget-exceeded call site (the
// maxTurns edge). It escalates once per budget window and closes nothing, so
// no cascade is enqueued: members stay alive for the next root input.
func (s *Work) escalateBudgetExceeded(ctx context.Context, conv *state.ConversationRecord, digest string) error {
	if s.Router == nil {
		return nil
	}
	return s.escalate(ctx, conv, digest)
}

// escalate hands a conversation's message to the coordination module, the one
// path every escalation takes — a root hands the thread to a person, a member
// closes and bubbles to its parent.
func (s *Work) escalate(ctx context.Context, conv *state.ConversationRecord, message string) error {
	_, err := command.SendWithContext[coordinationcontract.Escalate, coordinationcontract.Escalated](s.Commands, ctx,
		coordinationcontract.Escalate{Conversation: conv.Name, Reason: message})
	return err
}

// convByName re-reads a conversation by name, fresh — a task runs some time
// after accept, so it never trusts anything about the record beyond the
// name and whatever its own payload carries.
func (s *Work) convByName(ctx context.Context, name string) (*state.ConversationRecord, error) {
	conv, _, err := s.Conversations.Get(ctx, state.Key(name))
	if err != nil {
		return nil, err
	}
	return &conv, nil
}

// codeForRouterErr maps a chat.Router method's returned error onto the
// closed vocabulary (design D-6) for the ONE case these handlers can tell
// apart cheaply: the conversation this task names no longer exists.
// Everything else is left for Fail's own defensive ParseErrorCode fallback
// (CodeInternal, retried) — a Router method's internal errors are not typed
// finely enough here to do better without guessing.
func codeForRouterErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, state.ErrNotFound) {
		return consumer.WithCode(command.CodeNotFound, err)
	}
	return err
}

func (s *Work) taskClose(ctx context.Context, p conversationtask.CloseCommand) error {
	conv, err := s.convByName(ctx, p.Conversation)
	if err != nil {
		return codeForRouterErr(err)
	}
	if p.CascadeMember {
		// One node of a decomposed close cascade (design D-7, task 5.3): the
		// recursion closeWithCascade/cascadeCloseMembers used to perform
		// already ran at accept time (or at the controller's own call
		// site), as the ordered task list this task is one entry of — see
		// conversationtask.CloseMemberRequests' own doc comment.
		return codeForRouterErr(s.Router.CloseConversationReason(ctx, conv, p.Reason))
	}
	switch p.CloseKind {
	case conversationtask.CloseAuto:
		return codeForRouterErr(s.Router.AutoCloseConversation(ctx, conv, time.Duration(p.IdleForMS)*time.Millisecond))
	case conversationtask.CloseBudgetExceeded:
		return codeForRouterErr(s.escalate(ctx, conv, p.Reason))
	default: // conversationtask.CloseManual, and the empty default — a plain human close.
		if err := s.Router.CloseConversation(ctx, conv); err != nil {
			return codeForRouterErr(err)
		}
		s.emitCommandActivity(ctx, activity.KindCommandClose, conv.Name, p.Actor)
		return nil
	}
}

func (s *Work) taskExit(ctx context.Context, p conversationtask.ExitCommand) error {
	conv, err := s.convByName(ctx, p.Conversation)
	if err != nil {
		return codeForRouterErr(err)
	}
	return codeForRouterErr(s.Router.ReleaseRuntime(ctx, conv))
}

func (s *Work) taskReopen(ctx context.Context, p conversationtask.ReopenCommand) error {
	conv, err := s.convByName(ctx, p.Conversation)
	if err != nil {
		return codeForRouterErr(err)
	}
	// ReopenConversation's own refusals (not Closed, a successor still open,
	// a dangling ref) are all precondition_failed by design D-6's own
	// example ("a refused /exit mid-run must not become a surprise release
	// minutes later") — terminal, never retried, since re-running the exact
	// same check against the exact same state would refuse identically.
	if err := s.Router.ReopenConversation(ctx, conv); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return consumer.WithCode(command.CodeNotFound, err)
		}
		return consumer.WithCode(command.CodePreconditionFailed, err)
	}
	s.emitCommandActivity(ctx, activity.KindCommandReopen, conv.Name, p.Actor)
	return nil
}

// taskDelete deletes ONE conversation. design D-6/task 5.7: a conversation
// already gone is the outcome a delete wanted, so a not_found here is a
// SUCCESS, not a failure — this is what lets both a top-level delete and
// every cascade-member task it enqueues (handleConversationDelete,
// deepest-first) tolerate a descendant another path already removed.
func (s *Work) taskDelete(ctx context.Context, p conversationtask.DeleteCommand) error {
	if s.Router != nil {
		// Leaves first, re-listed at run time: a member opened or created since
		// accept is removed before its parent, never orphaned.
		if err := s.Router.DeleteTree(ctx, p.Conversation); err != nil {
			return err
		}
		s.emitCommandActivity(ctx, activity.KindCommandDelete, p.Conversation, p.Actor)
		return nil
	}
	if err := s.Conversations.Delete(ctx, state.Key(p.Conversation)); err != nil && !errors.Is(err, state.ErrNotFound) {
		return err // unparsed: Fail's own ParseErrorCode falls back to internal, retried
	}
	s.emitCommandActivity(ctx, activity.KindCommandDelete, p.Conversation, p.Actor)
	return nil
}

func (s *Work) taskResetContext(ctx context.Context, p conversationtask.ResetContextCommand) error {
	conv, err := s.convByName(ctx, p.Conversation)
	if err != nil {
		return codeForRouterErr(err)
	}
	if conv.ContextID() == "" {
		// nothing to clear — the same "cleared: false" success contextreset.go
		// reported inline. Still a performed command: its actor is recorded.
		s.emitCommandActivity(ctx, activity.KindCommandResetContext, conv.Name, p.Actor)
		return nil
	}
	if err := state.Patch(ctx, s.Conversations, conv, func(c *state.ConversationRecord) {
		c.RuntimeContextID = ""
		c.SessionID = ""
		c.ContextCheckpoint = nil
		c.SetCondition(state.Condition{
			Type: ConditionContextContinuity, Status: state.ConditionFalse,
			Reason: "ResetByOperator",
			Message: "an operator reset this conversation's context; its previous memory is " +
				"gone and the next run starts fresh",
		})
	}); err != nil {
		return codeForRouterErr(err)
	}
	s.announceContextReset(ctx, conv)
	s.emitCommandActivity(ctx, activity.KindCommandResetContext, conv.Name, p.Actor)
	return nil
}

// announceContextReset posts a notice to each bound thread — called from
// taskResetContext (convtasks.go), after the patch it announces has
// actually landed.
//
// A TYPED message, never rendered text: the manager composes meaning and the
// adapter composes presentation, so no transport dialect appears here.
func (s *Work) announceContextReset(ctx context.Context, conv *state.ConversationRecord) {
	if s.Ops == nil {
		return
	}
	for _, ref := range conv.ChannelRefs {
		var ch agentopsv1alpha1.Channel
		key := types.NamespacedName{Namespace: s.Namespaces.Control, Name: ref}
		if err := s.Reader.Get(ctx, key, &ch); err != nil {
			continue // channel gone: nobody left to tell
		}
		s.Ops.EnqueueMessage(ctx, &ch, conv, conv.ThreadFor(ref), channelscontract.Warn(
			"This conversation's stored context was reset by an operator. "+
				"Its previous memory is gone, and the next message starts fresh."))
	}
}

// fieldActor names the activity data key a command's attribution travels under.
const fieldActor = "actor"
