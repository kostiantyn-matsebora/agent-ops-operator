package handler

import (
	"context"
	"errors"
	"strings"

	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"

	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// channel reads a Channel by name from the control namespace; nil when it does
// not exist.
func (r *Router) channel(ctx context.Context, name string) *agentopsv1alpha1.Channel {
	if name == "" {
		return nil
	}
	var ch agentopsv1alpha1.Channel
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: name}, &ch); err != nil {
		return nil
	}
	return &ch
}

// DeliverReply applies signal-adapter-contract's four validation steps, in
// order, with the coordination-loop self-input guard inserted between step 2
// and step 3, then delivers the reply as a channel-inbound reply would.
func (r *Router) DeliverReply(ctx context.Context, d contract.DeliverReply) (contract.ReplyResult, error) {
	conv, reason, err := r.resolveReply(ctx, d)
	if err != nil {
		return contract.ReplyResult{}, err
	}
	if reason == contract.ReplyDropConversationClosed {
		r.sendClosedNotice(ctx, d.Channel, conv)
	}
	if reason != "" {
		return contract.ReplyResult{Reason: reason}, nil
	}
	ch := r.channel(ctx, d.Channel)
	if ch == nil {
		// Unreachable in practice — the bound check already proved a channel —
		// kept defensive rather than a nil dereference reaching the Router.
		return contract.ReplyResult{Reason: contract.ReplyDropChannelNotBound}, nil
	}
	outcome, err := r.HandleAddressedReply(ctx, ch, conv, d.Payload, d.Sender)
	if err != nil {
		return contract.ReplyResult{}, err
	}
	return contract.ReplyResult{Conversation: conv.Name, Performed: outcome == ReplyCommandPerformed}, nil
}

// resolveReply is a plain lookup by id: no claim, no Ready check, no pipeline
// check. The first failing step names its reason; "" means every step passed
// and conv is safe to act on. The Closed step alone returns its conv alongside
// the reason, so the caller can still tell the labelled surface about it.
//
// Self-input is checked BEFORE closed and before the bound check, mirroring
// HandleMessage's own order — a self-addressed channel is never actually a
// member of ChannelRefs, so checking it after channel_not_bound would mask
// every self_input case behind that reason instead.
func (r *Router) resolveReply(ctx context.Context, d contract.DeliverReply) (conv *state.ConversationRecord, reason string, err error) {
	conv, err = r.ConversationByID(ctx, d.ConversationID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return nil, contract.ReplyDropConversationUnknown, nil
		}
		return nil, "", err
	}
	if conv.CorrelationID != d.InitiationID {
		return nil, contract.ReplyDropCorrelationMismatch, nil
	}
	if d.Channel == conv.Name {
		// coordination-loop: a conversation must never receive its own output
		// as an input — the shape a self-feeding loop takes.
		return nil, contract.ReplyDropSelfInput, nil
	}
	if conv.Phase == state.PhaseClosed {
		return conv, contract.ReplyDropConversationClosed, nil
	}
	if !conv.BoundTo(d.Channel) {
		return nil, contract.ReplyDropChannelNotBound, nil
	}
	return conv, "", nil
}

// sendClosedNotice tells the labelled surface a reply addressed a Closed
// conversation, naming reopen. Best-effort: an unresolvable channel leaves
// nothing to tell.
func (r *Router) sendClosedNotice(ctx context.Context, channel string, conv *state.ConversationRecord) {
	ch := r.channel(ctx, channel)
	if ch == nil || conv == nil {
		return
	}
	r.Ops.EnqueueMessage(ctx, ch, conv, conv.ThreadFor(ch.Name), ClosedConversationNotice())
}

// Answer answers, in place, a chat command typed on a general surface — the
// listing, a bare /<pipeline> asking for its task, /close and /exit. They open
// and continue nothing, so no Signal is stored for them.
func (r *Router) Answer(ctx context.Context, a channelscontract.AnswerCommand) (channelscontract.Answered, error) {
	cmd := r.Peers.ParseAddressing(ctx, strings.TrimSpace(a.Text))
	if !cmd.Parsed || !channelscontract.AnswersInPlace(cmd.Pipeline, cmd.Rest) {
		return channelscontract.Answered{Outcome: channelscontract.OutcomeNotACommand}, nil
	}
	ch := r.channel(ctx, a.Channel)
	if ch == nil {
		return channelscontract.Answered{Outcome: channelscontract.OutcomeNoChannel}, nil
	}
	if err := r.HandleCommand(ctx, ch, cmd, Speaker{Sender: a.Sender, MessageID: a.Message, Reader: a.Reader}); err != nil {
		return channelscontract.Answered{}, err
	}
	return channelscontract.Answered{Outcome: channelscontract.OutcomeAnswered}, nil
}
