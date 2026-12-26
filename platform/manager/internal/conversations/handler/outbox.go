package handler

import (
	"context"

	corev1 "k8s.io/api/core/v1"

	"encoding/json"
	"fmt"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// Outbox is what the conversation code says to a chat surface: the messages and
// topic ops of a conversation's life, composed here as plain contract data and
// sent to the channels module, which owns the queue. A nil Outbox is a manager
// with chat switched off.
type Outbox struct {
	Peers Peers
}

// NewOutbox is an Outbox over the peers' channels module.
func NewOutbox(p Peers) *Outbox { return &Outbox{Peers: p} }

// refOf is the identity an op derives its id from, read off a record; nil for a
// general-surface notice.
func refOf(conv *state.ConversationRecord) *channelscontract.ConversationRef {
	if conv == nil {
		return nil
	}
	return &channelscontract.ConversationRef{
		Name: conv.Name, ID: conv.ID, CorrelationID: conv.CorrelationID, Title: conv.Title, Reopens: conv.Reopens,
	}
}

// EnqueueMessage queues one semantic message. Fire-and-forget. conv is nilable:
// a general-surface notice belongs to no conversation.
func (o *Outbox) EnqueueMessage(ctx context.Context, ch *agentopsv1alpha1.Channel, conv *state.ConversationRecord, threadID *string, msg channelscontract.Message) {
	o.Peers.Enqueue(ctx, channelscontract.EnqueueOp{
		Kind: channelscontract.EnqueueMessage, Channel: ch.Name, Adapter: ch.Spec.Adapter, Conversation: refOf(conv), ThreadID: threadID, Message: &msg,
	})
}

// EnqueueFarewell posts a conversation's closing notice, exactly once however
// many times a close is retried.
func (o *Outbox) EnqueueFarewell(ctx context.Context, ch *agentopsv1alpha1.Channel, conv *state.ConversationRecord, threadID *string, msg channelscontract.Message) {
	o.Peers.Enqueue(ctx, channelscontract.EnqueueOp{
		Kind: channelscontract.EnqueueFarewell, Channel: ch.Name, Adapter: ch.Spec.Adapter, Conversation: refOf(conv), ThreadID: threadID, Message: &msg,
	})
}

// EnqueueEnsureTopic queues topic creation for a conversation on one of its
// bound channels.
func (o *Outbox) EnqueueEnsureTopic(ctx context.Context, ch *agentopsv1alpha1.Channel, conv *state.ConversationRecord, topic channelscontract.TopicDescriptor) {
	o.Peers.Enqueue(ctx, channelscontract.EnqueueOp{
		Kind: channelscontract.EnqueueEnsureTopic, Channel: ch.Name, Adapter: ch.Spec.Adapter, Conversation: refOf(conv), Topic: &topic,
	})
}

// EnqueueCloseTopic queues archiving of one conversation thread.
func (o *Outbox) EnqueueCloseTopic(ctx context.Context, ch *agentopsv1alpha1.Channel, threadID string, conv *state.ConversationRecord) {
	o.Peers.Enqueue(ctx, channelscontract.EnqueueOp{
		Kind: channelscontract.EnqueueCloseTopic, Channel: ch.Name, Adapter: ch.Spec.Adapter, Conversation: refOf(conv), ThreadID: &threadID,
	})
}

// EnqueueDeleteConversation tells one bound thread its conversation is gone.
func (o *Outbox) EnqueueDeleteConversation(ctx context.Context, ch *agentopsv1alpha1.Channel, threadID string, conv *state.ConversationRecord) {
	o.Peers.Enqueue(ctx, channelscontract.EnqueueOp{
		Kind: channelscontract.EnqueueDeleteConversation, Channel: ch.Name, Adapter: ch.Spec.Adapter, Conversation: refOf(conv), ThreadID: &threadID,
	})
}

// DeleteOpPending reports whether a thread's delete-conversation op is still
// queued.
func (o *Outbox) DeleteOpPending(ctx context.Context, conv *state.ConversationRecord, channel string) bool {
	return o.Peers.DeleteOpPending(ctx, conv.Name, conv.ID, channel)
}

// podJSON serializes a pod for a contract that carries it as a manifest.
func podJSON(pod *corev1.Pod) ([]byte, error) {
	raw, err := json.Marshal(pod)
	if err != nil {
		return nil, fmt.Errorf("serialize pod %s: %w", pod.Name, err)
	}
	return raw, nil
}
