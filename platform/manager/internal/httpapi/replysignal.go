// replysignal.go is the addressed-reply lane the ingest handler (ingestSignal,
// ingesttask.go) hands off to: a chat signal carrying conversationId
// (design D-i of channel-output-only) addresses an EXISTING conversation by
// a plain lookup, bypassing the claim/admit/route machinery entirely — no
// Pipeline, no Ready check, no cooldown, no backlog check (MGR-2 is
// unaffected). signal-adapter-contract's own four validation steps, in
// order, plus the self-input guard coordination-loop restates for this lane,
// decide whether the reply is appended; chat.Router.HandleAddressedReply then
// does exactly what a channel-inbound reply already does once that is
// settled.
package httpapi

import (
	"context"
	"errors"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// Reply drop reasons (signal-adapter-contract's validation table, plus
// coordination-loop's self-input guard) — the Signal's own status.reason,
// never the response, exactly like every other drop this package records.
const (
	ReplyDropConversationUnknown = "conversation_unknown"
	ReplyDropCorrelationMismatch = "correlation_mismatch"
	ReplyDropConversationClosed  = "conversation_closed"
	ReplyDropChannelNotBound     = "channel_not_bound"
	ReplyDropSelfInput           = "self_input"
)

// handleReplySignal is the "in.signal" consumer's addressed-reply branch.
// taskUID names the stored Signal when the signal carries no signalId,
// exactly as the unaddressed lane's publishOne does — the two schemes share
// one name derivation, so a redelivery of either kind dedupes the same way.
func (s *Server) handleReplySignal(ctx context.Context, source *agentopsv1alpha1.SignalSource, sig *NormalizedSignal, conversationID, taskUID string) error {
	conv, reason, err := s.resolveReply(ctx, conversationID, sig)
	if err != nil {
		return err
	}
	if reason == ReplyDropConversationClosed {
		s.sendClosedNotice(ctx, sig, conv)
	}
	if reason != "" {
		return s.recordReplyDrop(ctx, source, sig, taskUID, reason)
	}
	ch := s.chatChannel(ctx, *sig)
	if ch == nil {
		// Unreachable in practice — step 4 already proved a bound channel —
		// kept defensive rather than a nil dereference reaching the Router.
		return s.recordReplyDrop(ctx, source, sig, taskUID, ReplyDropChannelNotBound)
	}
	outcome, err := s.Router.HandleAddressedReply(ctx, ch, conv, sig.Payload, sig.Labels[LabelChatSender])
	if err != nil {
		return err
	}
	// The reply entered through THIS source and bypassed the claim, so no
	// signal.claimed ever draws its hop: record the one it took, source ->
	// conversation, or the source reads as idle while it carries every reply.
	s.Activity.Emit(activity.Event{
		Kind:         activity.KindSignalReplied,
		From:         activity.Node(activity.NodeSignalSource, source.Name),
		To:           activity.Node(activity.NodeConversation, conv.Name),
		Conversation: conv.Name,
		Code:         orDefault(sig.Kind, KindChat),
		Detail:       sig.InitiationID,
	})
	if outcome == chat.ReplyCommandPerformed {
		// Mirrors answerCommands' own in-place-answered commands: a typed
		// /close or /exit opens and continues nothing, so it is not a
		// message to queue and no Signal is stored for it.
		return nil
	}
	return s.recordReplyRouted(ctx, source, sig, taskUID)
}

// resolveReply applies signal-adapter-contract's four validation steps, in
// order (design D-i), with the coordination-loop self-input guard inserted
// between step 2 and step 3: a plain lookup by id, no claim, no Ready check,
// no pipeline check. The first failing step names its reason; "" means every
// step passed and conv is safe to act on. The Closed step alone returns its
// conv alongside the reason, so the caller can still tell the labelled
// surface about it (conversation-close).
//
// Self-input is checked BEFORE closed and before the bound check, mirroring
// HandleMessage's own order (router.go) — a self-addressed channel is never
// actually a member of ChannelRefs, so checking it after channel_not_bound
// would mask every self_input case behind that reason instead.
func (s *Server) resolveReply(ctx context.Context, conversationID string, sig *NormalizedSignal) (conv *state.ConversationRecord, reason string, err error) {
	conv, err = s.Router.ConversationByID(ctx, conversationID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return nil, ReplyDropConversationUnknown, nil
		}
		return nil, "", err
	}
	if conv.CorrelationID != sig.InitiationID {
		return nil, ReplyDropCorrelationMismatch, nil
	}
	channel := sig.Labels[LabelChatChannel]
	if channel == conv.Name {
		// coordination-loop: a conversation must never receive its own
		// output as an input — the shape a self-feeding loop takes.
		return nil, ReplyDropSelfInput, nil
	}
	if conv.Phase == state.PhaseClosed {
		return conv, ReplyDropConversationClosed, nil
	}
	if !conv.BoundTo(channel) {
		return nil, ReplyDropChannelNotBound, nil
	}
	return conv, "", nil
}

// sendClosedNotice tells the labelled surface a reply addressed a Closed
// conversation (conversation-close: "told... as a notice on that surface's
// thread"), naming reopen. Best-effort: an unresolvable channel leaves
// nothing to tell, same as any other op this package fires and forgets.
func (s *Server) sendClosedNotice(ctx context.Context, sig *NormalizedSignal, conv *state.ConversationRecord) {
	ch := s.chatChannel(ctx, *sig)
	if ch == nil || conv == nil {
		return
	}
	s.Router.Ops.EnqueueMessage(ctx, ch, conv, conv.ThreadFor(ch.Name), chat.ClosedConversationNotice())
}

// replyOutcome is recordReplySignal's phase and reason, bundled to stay
// under the argument-limit linter (revive) without losing either field.
type replyOutcome struct {
	Phase  string
	Reason string
}

// recordReplySignal stores one Signal CR for a reply, in its FINAL phase —
// unlike publishOne's unaddressed signals, a reply's whole outcome is
// already decided by the time this runs, so there is no separate routing
// pass left to write it Pending for. Named exactly as publishOne names an
// unaddressed one, so the two schemes never collide and a redelivery of this
// same task dedupes the same way (AlreadyExists).
func (s *Server) recordReplySignal(ctx context.Context, source *agentopsv1alpha1.SignalSource, in *NormalizedSignal, taskUID string, outcome replyOutcome) error {
	name := signalNameFromTask(taskUID)
	if in.SignalID != "" {
		name = agentopsv1alpha1.SignalNameFor(source.Name, in.SignalID)
	}
	_, _, err := s.Signals.Create(ctx, state.Key(name), state.SignalRecord{
		SourceID:     string(source.UID),
		SourceRef:    source.Name,
		Adapter:      source.Spec.Adapter,
		InitiationID: in.InitiationID,
		SignalID:     in.SignalID,
		Kind:         in.Kind,
		Title:        in.Title,
		Severity:     string(in.Severity),
		Labels:       boundedLabels(in.Labels),
		Reader:       in.Reader,
		Payload:      in.Payload,
		Phase:        outcome.Phase,
		Reason:       outcome.Reason,
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, state.ErrAlreadyExists):
		return nil // already recorded by an earlier attempt of this same task
	default:
		return fmt.Errorf("store reply signal for %q: %w", in.InitiationID, err)
	}
}

// recordReplyDrop stores the Signal dropped with reason, the audit trail
// signal-adapter-contract's validation table requires of every refused step.
func (s *Server) recordReplyDrop(ctx context.Context, source *agentopsv1alpha1.SignalSource, in *NormalizedSignal, taskUID, reason string) error {
	if err := s.recordReplySignal(ctx, source, in, taskUID, replyOutcome{Phase: state.SignalDropped, Reason: reason}); err != nil {
		return err
	}
	log.FromContext(ctx).Info("reply signal dropped", "source", source.Name, "reason", reason, "initiationId", in.InitiationID)
	return nil
}

// recordReplyRouted stores the Signal for a reply that was appended, after
// the append itself succeeded.
func (s *Server) recordReplyRouted(ctx context.Context, source *agentopsv1alpha1.SignalSource, in *NormalizedSignal, taskUID string) error {
	return s.recordReplySignal(ctx, source, in, taskUID, replyOutcome{Phase: state.SignalRouted})
}
