// HandleConvTask is the "conv" queue's consumer.HandlerFunc (async-command-
// bus, task 5.2/5.3/5.5/5.6): the PROCESS half of every verb accept.go
// enqueues, and of the two verbs internal/controller's reconciler enqueues
// directly (task 5.4). Registered against a consumer.Pool from cmd/manager,
// it runs on whichever replica next claims the task — never gated on
// leader election, unlike the chat/signal reconcilers these verbs used to
// run inside.
//
// Every verb below is a thin call into a chat.Router/Server method that
// already existed before this change — close, exit, reopen, reset-context,
// CloseCoordinated, Escalate — and is UNCHANGED by it: this file only moves
// WHEN they run, never WHAT they do. The one exception is VerbClose's own
// CascadeMember branch, which calls the NEW CloseConversationReason rather
// than a recursive Router method — see that field's own doc comment
// (internal/convtask.Payload). See accept.go's package doc for which verb
// gets which Key and which close-shaped verb's cascade is decomposed per
// design D-7 (task 5.3) versus left wholesale (plain chat `/close`).
package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/consumer"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/controller"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convtask"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// emitCommandActivity records a /command/* verb's attribution (design D-c of
// channel-output-only): the activity event the command emits, and the log
// line beside it. A no-op when actor is empty — every OTHER producer of a
// "conv" task (a typed chat /close, the idle timer, a budget edge) leaves
// Payload.Actor unset, and this is the one place that distinction matters,
// since those must stay exactly as silent here as they always have been.
func (s *Server) emitCommandActivity(ctx context.Context, kind, conversation, actor string) {
	if actor == "" {
		return
	}
	s.Activity.Emit(activity.Event{
		Kind:         kind,
		From:         activity.Node(activity.NodeManager, activity.NodeManager),
		To:           activity.Node(activity.NodeConversation, conversation),
		Conversation: conversation,
		Data:         map[string]string{"actor": actor},
	})
	log.FromContext(ctx).Info("command applied", "kind", kind, "conversation", conversation, "actor", actor)
}

// HandleConvTask decodes task.Payload (convtask.Decode) and dispatches on
// its Verb. An unreadable payload or an unknown verb is
// commandbus.CodeInvalidCommand (design D-6: straight to dead — a producer
// bug, never worth retrying).
func (s *Server) HandleConvTask(ctx context.Context, task commandbus.Task) error {
	p, err := convtask.Decode(task.Payload)
	if err != nil {
		return consumer.WithCode(commandbus.CodeInvalidCommand,
			fmt.Errorf("conv task %s: decode payload: %w", task.UID, err))
	}
	switch p.Verb {
	case convtask.VerbClose:
		return s.taskClose(ctx, &p)
	case convtask.VerbExit:
		return s.taskExit(ctx, &p)
	case convtask.VerbReopen:
		return s.taskReopen(ctx, &p)
	case convtask.VerbDelete:
		return s.taskDelete(ctx, &p)
	case convtask.VerbResetContext:
		return s.taskResetContext(ctx, &p)
	case convtask.VerbInboundMessage:
		return s.taskInboundMessage(ctx, &p)
	case convtask.VerbCloseCoordinated:
		return s.taskCloseCoordinated(ctx, &p)
	case convtask.VerbEscalate:
		return s.taskEscalate(ctx, &p)
	default:
		return consumer.WithCode(commandbus.CodeInvalidCommand,
			fmt.Errorf("conv task %s: unknown verb %q", task.UID, p.Verb))
	}
}

// escalateBudgetExceeded is handleWorkDone's budget-exceeded call site (the
// maxTurns edge). It escalates once per budget window and closes nothing, so
// no cascade is enqueued: members stay alive for the next root input.
func (s *Server) escalateBudgetExceeded(ctx context.Context, conv *state.ConversationRecord, digest string) error {
	if s.Router == nil {
		return nil
	}
	return s.Router.EscalateBudgetExceeded(ctx, conv, digest)
}

// convByName re-reads a conversation by name, fresh — a task runs some time
// after accept, so it never trusts anything about the record beyond the
// name and whatever its own payload carries.
func (s *Server) convByName(ctx context.Context, name string) (*state.ConversationRecord, error) {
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
		return consumer.WithCode(commandbus.CodeNotFound, err)
	}
	return err
}

func (s *Server) taskClose(ctx context.Context, p *convtask.Payload) error {
	conv, err := s.convByName(ctx, p.Conversation)
	if err != nil {
		return codeForRouterErr(err)
	}
	if p.CascadeMember {
		// One node of a decomposed close cascade (design D-7, task 5.3): the
		// recursion closeWithCascade/cascadeCloseMembers used to perform
		// already ran at accept time (or at the controller's own call
		// site), as the ordered task list this task is one entry of — see
		// convtask.CloseMemberRequests' own doc comment.
		return codeForRouterErr(s.Router.CloseConversationReason(ctx, conv, p.Reason))
	}
	switch p.CloseKind {
	case convtask.CloseAuto:
		return codeForRouterErr(s.Router.AutoCloseConversation(ctx, conv, time.Duration(p.IdleForMS)*time.Millisecond))
	case convtask.CloseBudgetExceeded:
		return codeForRouterErr(s.Router.EscalateBudgetExceeded(ctx, conv, p.Reason))
	default: // convtask.CloseManual, and the empty default — a plain human close.
		if err := s.Router.CloseConversation(ctx, conv); err != nil {
			return codeForRouterErr(err)
		}
		s.emitCommandActivity(ctx, activity.KindCommandClose, conv.Name, p.Actor)
		return nil
	}
}

func (s *Server) taskExit(ctx context.Context, p *convtask.Payload) error {
	conv, err := s.convByName(ctx, p.Conversation)
	if err != nil {
		return codeForRouterErr(err)
	}
	return codeForRouterErr(s.Router.ReleaseRuntime(ctx, conv))
}

func (s *Server) taskReopen(ctx context.Context, p *convtask.Payload) error {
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
			return consumer.WithCode(commandbus.CodeNotFound, err)
		}
		return consumer.WithCode(commandbus.CodePreconditionFailed, err)
	}
	s.emitCommandActivity(ctx, activity.KindCommandReopen, conv.Name, p.Actor)
	return nil
}

// taskDelete deletes ONE conversation. design D-6/task 5.7: a conversation
// already gone is the outcome a delete wanted, so a not_found here is a
// SUCCESS, not a failure — this is what lets both a top-level delete and
// every cascade-member task it enqueues (handleConversationDelete,
// deepest-first) tolerate a descendant another path already removed.
func (s *Server) taskDelete(ctx context.Context, p *convtask.Payload) error {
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

func (s *Server) taskResetContext(ctx context.Context, p *convtask.Payload) error {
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
			Type: controller.ConditionContextContinuity, Status: state.ConditionFalse,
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

// taskInboundMessage replays HandleMessage WHOLESALE rather than redoing
// only "what's left" after accept's own self-input/closed checks
// (handleChannelInbound): HandleMessage already re-derives both from fresh
// state and is idempotent either way, so calling it unchanged is simpler
// and safer than forking its logic in two places that must then be kept in
// step. Accept's own checks exist to answer the COMMON case immediately,
// with no task at all — this is what runs on every message that cleared
// them.
func (s *Server) taskInboundMessage(ctx context.Context, p *convtask.Payload) error {
	var ch agentopsv1alpha1.Channel
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: p.Channel}, &ch); err != nil {
		if apierrors.IsNotFound(err) {
			return consumer.WithCode(commandbus.CodeNotFound, err)
		}
		return err
	}
	if err := s.Router.HandleMessage(ctx, &ch, chat.InboundMessage{ThreadID: p.ThreadID, Text: p.Text, Sender: p.Sender}); err != nil {
		if errors.Is(err, chat.ErrSelfInput) {
			return consumer.WithCode(commandbus.CodeInvalidCommand, err)
		}
		return err
	}
	return nil
}

// taskCloseCoordinated is /coordinate/close's own task (async-command-bus
// task 5.2/5.5, replacing what handleCoordinateClose used to call inline):
// re-reads the ACTING caller fresh by name — a task runs some time after
// accept, so, exactly like every other handler in this file, it trusts
// nothing about either conversation beyond the two names its payload
// carries — then calls Router.CloseCoordinated UNCHANGED. That unchanged
// call is also this cascade's own "ancestor re-checks its descendants at
// run time" step (design D-7): it re-lists caller's/target's live causedBy
// members fresh when THIS task runs, closing any straggler invoked between
// accept and now, exactly as it always has.
func (s *Server) taskCloseCoordinated(ctx context.Context, p *convtask.Payload) error {
	caller, err := s.convByName(ctx, p.Caller)
	if err != nil {
		return codeForRouterErr(err)
	}
	return codeForCoordinateErr(s.Router.CloseCoordinated(ctx, caller, p.Conversation, p.Reason))
}

// taskEscalate is /coordinate/escalate's own task (task 5.2/5.5), and the
// FINAL request of a budget-exceeded cascade (task 5.3) — every member of
// which has already closed, on the same root key, strictly before this
// task is claimable. Conversation names the escalating conversation
// itself; Reason carries the message/digest.
func (s *Server) taskEscalate(ctx context.Context, p *convtask.Payload) error {
	conv, err := s.convByName(ctx, p.Conversation)
	if err != nil {
		return codeForRouterErr(err)
	}
	return codeForCoordinateErr(s.Router.Escalate(ctx, conv, p.Reason))
}

// codeForCoordinateErr maps a CloseCoordinated/Escalate refusal onto the
// commandbus closed vocabulary (design D-6) by REUSING statusFor
// (coordinate.go) — the exact classification the HTTP handlers already
// gave these same errors (a scope mistake is 403, never worth retrying),
// so the two surfaces cannot drift apart by having two lists of the same
// errors.
func codeForCoordinateErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, state.ErrNotFound) {
		return consumer.WithCode(commandbus.CodeNotFound, err)
	}
	switch statusFor(err) {
	case 401, 403:
		return consumer.WithCode(commandbus.CodeForbidden, err)
	default:
		return err // unparsed: Fail's own ParseErrorCode fallback -> internal, retried
	}
}

// inboundMessageCommandID is design D-9's inbound-dedup rule for a channel
// message: the caller's own Idempotency-Key when it presented one, else a
// key derived from channel, thread, text and sender — "no adapter has to
// change" (D-9), so this is computed manager-side, never required of the
// caller.
//
// Hashed rather than carried verbatim: a CommandID is compared for equality
// only (commandbus.CommandID's own doc), and the raw text can be arbitrarily
// long, carry newlines, or exceed whatever a backend is comfortable using as
// a map/bucket key.
func inboundMessageCommandID(idempotencyKey, channel, threadID, text, sender string) commandbus.CommandID {
	if idempotencyKey != "" {
		return commandbus.CommandID("inbound:" + idempotencyKey)
	}
	h := sha256.Sum256([]byte(channel + "\x00" + threadID + "\x00" + text + "\x00" + sender))
	return commandbus.CommandID("inbound:" + hex.EncodeToString(h[:]))
}
