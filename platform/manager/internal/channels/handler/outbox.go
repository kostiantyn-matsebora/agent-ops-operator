package handler

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// Outbox answers the producers of a conversation's lifecycle — the
// conversations module — that ask for an op on a Channel's queue. It holds the
// live objects (the queue, the reader of the Channel CRs) so the caller sends
// plain data: a Channel's name, the conversation's identity, the message.
type Outbox struct {
	// Ops is the queue every op is enqueued on.
	Ops *OpQueue
}

// Enqueue queues one op. The op names its Channel and the adapter serving it,
// as the producer holds both already; a queue entry for a Channel deleted a
// moment later is dropped by the adapter's own read, as it always was.
func (o *Outbox) Enqueue(ctx context.Context, c contract.EnqueueOp) (contract.OpEnqueued, error) {
	if c.Channel == "" {
		return contract.OpEnqueued{}, kernel.Refuse(kernel.CodeInvalidCommand, "an op names the channel it is addressed to")
	}
	ch := agentopsv1alpha1.Channel{ObjectMeta: metav1.ObjectMeta{Name: c.Channel}}
	ch.Spec.Adapter = c.Adapter
	conv := recordOf(c.Conversation)
	var err error
	switch c.Kind {
	case contract.EnqueueMessage:
		err = o.enqueueMessage(ctx, &ch, conv, c)
	case contract.EnqueueFarewell:
		err = o.enqueueFarewell(ctx, &ch, conv, c)
	case contract.EnqueueEnsureTopic:
		err = o.enqueueEnsureTopic(ctx, &ch, conv, c)
	case contract.EnqueueCloseTopic, contract.EnqueueDeleteConversation:
		err = o.enqueueThreadOp(ctx, &ch, conv, c)
	default:
		err = kernel.Refuse(kernel.CodeInvalidCommand, fmt.Sprintf("unknown op kind %q", c.Kind))
	}
	return contract.OpEnqueued{}, err
}

func (o *Outbox) enqueueMessage(ctx context.Context, ch *agentopsv1alpha1.Channel, conv *state.ConversationRecord, c contract.EnqueueOp) error {
	if c.Message == nil {
		return kernel.Refuse(kernel.CodeInvalidCommand, "a message op carries a message")
	}
	o.Ops.EnqueueMessage(ctx, ch, conv, c.ThreadID, *c.Message)
	return nil
}

func (o *Outbox) enqueueFarewell(ctx context.Context, ch *agentopsv1alpha1.Channel, conv *state.ConversationRecord, c contract.EnqueueOp) error {
	if c.Message == nil || conv == nil {
		return kernel.Refuse(kernel.CodeInvalidCommand, "a farewell carries a message and a conversation")
	}
	o.Ops.EnqueueFarewell(ctx, ch, conv, c.ThreadID, *c.Message)
	return nil
}

func (o *Outbox) enqueueEnsureTopic(ctx context.Context, ch *agentopsv1alpha1.Channel, conv *state.ConversationRecord, c contract.EnqueueOp) error {
	if c.Topic == nil || conv == nil {
		return kernel.Refuse(kernel.CodeInvalidCommand, "an ensure-topic carries a descriptor and a conversation")
	}
	o.Ops.EnqueueEnsureTopic(ctx, ch, conv, *c.Topic)
	return nil
}

func (o *Outbox) enqueueThreadOp(ctx context.Context, ch *agentopsv1alpha1.Channel, conv *state.ConversationRecord, c contract.EnqueueOp) error {
	if c.ThreadID == nil || conv == nil {
		return kernel.Refuse(kernel.CodeInvalidCommand, "a "+c.Kind+" carries a thread and a conversation")
	}
	if c.Kind == contract.EnqueueCloseTopic {
		o.Ops.EnqueueCloseTopic(ctx, ch, *c.ThreadID, conv)
		return nil
	}
	o.Ops.EnqueueDeleteConversation(ctx, ch, *c.ThreadID, conv)
	return nil
}

// DeleteOpPending answers whether a thread's delete-conversation op is still
// queued.
func (o *Outbox) DeleteOpPending(q contract.DeleteOpPending) (contract.DeleteOpPendingAnswer, error) {
	return contract.DeleteOpPendingAnswer{
		Pending: o.Ops.Pending(domain.DeleteConversationOpID(q.Conversation, q.ConversationID, q.Channel)),
	}, nil
}

// recordOf is the identity the queue derives an op from: nil for a
// general-surface notice, which belongs to no conversation.
func recordOf(ref *contract.ConversationRef) *state.ConversationRecord {
	if ref == nil {
		return nil
	}
	return &state.ConversationRecord{
		Name: ref.Name, ID: ref.ID, CorrelationID: ref.CorrelationID, Title: ref.Title, Reopens: ref.Reopens,
	}
}
