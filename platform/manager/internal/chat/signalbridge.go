package chat

import (
	"context"
	"errors"
	"strings"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channels "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	conversations "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/domain/addressing"
)

// SignalBridge answers the parts of the channels and conversations contracts
// the signals module asks, over the existing router and operation queue. It is
// the transitional implementation cmd/manager registers until those two
// modules own it (manager-modulith sections 7 and 10).
type SignalBridge struct {
	// Reader reads the Channel a chat signal names.
	Reader client.Reader
	// Namespace is the control namespace the Channel lives in.
	Namespace string
	// Router answers commands and delivers replies. Nil makes both refuse.
	Router *Router
	// Ops carries the notices, fire-and-forget. Nil skips them.
	Ops *channelshandler.OpQueue
}

// channel reads a Channel by name; nil when it does not exist.
func (b *SignalBridge) channel(ctx context.Context, name string) *agentopsv1alpha1.Channel {
	if name == "" {
		return nil
	}
	var ch agentopsv1alpha1.Channel
	if err := b.Reader.Get(ctx, types.NamespacedName{Namespace: b.Namespace, Name: name}, &ch); err != nil {
		return nil
	}
	return &ch
}

// ChannelExists answers whether a Channel exists.
func (b *SignalBridge) ChannelExists(q channels.ChannelQuery) (channels.ChannelExists, error) {
	return channels.ChannelExists{Exists: b.channel(context.Background(), q.Name) != nil}, nil
}

// ChatText answers how a chat payload parses.
func (b *SignalBridge) ChatText(q channels.ChatTextQuery) (channels.ChatText, error) {
	cmd, ok := addressing.Parse(strings.TrimSpace(q.Text))
	if !ok {
		return channels.ChatText{}, nil
	}
	return channels.ChatText{Addressed: true, Target: cmd.Pipeline, Task: cmd.Rest, AnswersInPlace: AnswersInPlace(cmd)}, nil
}

// Notify posts a warning on a Channel, linked to the message that provoked it.
func (b *SignalBridge) Notify(ctx context.Context, n channels.Notify) (channels.Notified, error) {
	if b.Ops == nil {
		return channels.Notified{}, nil
	}
	ch := b.channel(ctx, n.Channel)
	if ch == nil {
		return channels.Notified{}, nil
	}
	msg := channelsdomain.Warn(n.Text)
	msg.InReplyTo = n.InReplyTo
	if len(n.Choices) > 0 {
		msg.Choices = make([]channelsdomain.Choice, 0, len(n.Choices))
		for _, c := range n.Choices {
			msg.Choices = append(msg.Choices, channelsdomain.Choice(c))
		}
	}
	b.Ops.EnqueueMessage(ctx, ch, nil, nil, msg)
	return channels.Notified{}, nil
}

// Answer answers, in place, a chat command typed on a general surface — the
// listing, a bare /<pipeline> asking for its task, /close and /exit. They open
// and continue nothing, so no Signal is stored for them.
func (b *SignalBridge) Answer(ctx context.Context, a channels.AnswerCommand) (channels.Answered, error) {
	cmd, ok := addressing.Parse(strings.TrimSpace(a.Text))
	if !ok || !AnswersInPlace(cmd) {
		return channels.Answered{Outcome: channels.OutcomeNotACommand}, nil
	}
	ch := b.channel(ctx, a.Channel)
	if ch == nil {
		return channels.Answered{Outcome: channels.OutcomeNoChannel}, nil
	}
	if err := b.Router.HandleCommand(ctx, ch, cmd, a.Sender, a.Message, a.Reader); err != nil {
		return channels.Answered{}, err
	}
	return channels.Answered{Outcome: channels.OutcomeAnswered}, nil
}

// DeliverReply applies signal-adapter-contract's four validation steps, in
// order, with the coordination-loop self-input guard inserted between step 2
// and step 3, then delivers the reply as a channel-inbound reply would.
func (b *SignalBridge) DeliverReply(ctx context.Context, r conversations.DeliverReply) (conversations.ReplyResult, error) {
	conv, reason, err := b.resolveReply(ctx, r)
	if err != nil {
		return conversations.ReplyResult{}, err
	}
	if reason == conversations.ReplyDropConversationClosed {
		b.sendClosedNotice(ctx, r.Channel, conv)
	}
	if reason != "" {
		return conversations.ReplyResult{Reason: reason}, nil
	}
	ch := b.channel(ctx, r.Channel)
	if ch == nil {
		// Unreachable in practice — the bound check already proved a channel —
		// kept defensive rather than a nil dereference reaching the Router.
		return conversations.ReplyResult{Reason: conversations.ReplyDropChannelNotBound}, nil
	}
	outcome, err := b.Router.HandleAddressedReply(ctx, ch, conv, r.Payload, r.Sender)
	if err != nil {
		return conversations.ReplyResult{}, err
	}
	return conversations.ReplyResult{Conversation: conv.Name, Performed: outcome == ReplyCommandPerformed}, nil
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
func (b *SignalBridge) resolveReply(ctx context.Context, r conversations.DeliverReply) (conv *state.ConversationRecord, reason string, err error) {
	conv, err = b.Router.ConversationByID(ctx, r.ConversationID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return nil, conversations.ReplyDropConversationUnknown, nil
		}
		return nil, "", err
	}
	if conv.CorrelationID != r.InitiationID {
		return nil, conversations.ReplyDropCorrelationMismatch, nil
	}
	if r.Channel == conv.Name {
		// coordination-loop: a conversation must never receive its own output
		// as an input — the shape a self-feeding loop takes.
		return nil, conversations.ReplyDropSelfInput, nil
	}
	if conv.Phase == state.PhaseClosed {
		return conv, conversations.ReplyDropConversationClosed, nil
	}
	if !conv.BoundTo(r.Channel) {
		return nil, conversations.ReplyDropChannelNotBound, nil
	}
	return conv, "", nil
}

// sendClosedNotice tells the labelled surface a reply addressed a Closed
// conversation, naming reopen. Best-effort: an unresolvable channel leaves
// nothing to tell.
func (b *SignalBridge) sendClosedNotice(ctx context.Context, channel string, conv *state.ConversationRecord) {
	ch := b.channel(ctx, channel)
	if ch == nil || conv == nil {
		return
	}
	b.Router.Ops.EnqueueMessage(ctx, ch, conv, conv.ThreadFor(ch.Name), ClosedConversationNotice())
}
