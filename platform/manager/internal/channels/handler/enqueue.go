package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/log"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// EnqueueEnsureTopic queues topic creation for a conversation on ONE of its
// bound channels. The id is stable per conversation×channel so
// reconcile-driven re-enqueues dedup while one is pending and after
// completion.
// The descriptor carries the same facts as the first card in the thread, so an
// adapter can choose not to repeat itself — the alert name in the topic, the
// labels in the card — and can enforce its own naming limits (Telegram forum
// topics cap at 128 characters) instead of receiving a title already cut to a
// length the manager guessed at.
func (q *OpQueue) EnqueueEnsureTopic(ctx context.Context, ch *agentopsv1alpha1.Channel, conv *state.ConversationRecord, topic domain.TopicDescriptor) {
	topic.Conversation = conv.Name
	if topic.Title == "" {
		topic.Title = conv.Title
	}
	if topic.Title == "" {
		topic.Title = conv.Name
	}
	// ':' keeps the id a single URL path segment for /channel/ops/{id}/done.
	// The reopen counter keeps the id STABLE (so reconciliation re-derives it)
	// while making each reopen's request distinct — without it a reopen's
	// ensure-topic dedups against the original topic creation and never reaches
	// the adapter.
	//
	// UID, not just name: AllocateName reuses a name once its holder is
	// deleted, and the bus's own dedup window outlives any one Conversation. A
	// freshly created object sharing a deleted one's exact name would
	// otherwise derive the SAME id as that deleted conversation's already-
	// completed ensure-topic, silently dropping the new one's own enqueue —
	// measured live: `chat-echo-console` recreated across two sequential
	// smoke tests never got a thread id, because the manager process (and its
	// in-memory dedup window) outlived the first one.
	id := domain.EnsureTopicOpID(conv.Name, conv.ID, ch.Name, int(conv.Reopens))
	op := &Op{
		ID: id, Channel: ch.Name, Conversation: conv.Name, ConversationID: conv.ID, CorrelationID: conv.CorrelationID,
		Kind: domain.OpEnsureTopic, Topic: &topic, channelType: ch.Spec.Adapter, stable: true,
	}
	if q.IsReceipt(ch.Spec.Adapter) {
		// A feed adapter is told its thread, never asked for one: nothing comes
		// back from a stream.
		if conv.ID == "" {
			log.FromContext(ctx).Error(errors.New("conversation has no UID"), "enqueue ensure-topic on a receipt channel", "conversation", conv.Name, "channel", ch.Name)
			return
		}
		tid := ReceiptThreadID(conv)
		op.ThreadID = &tid
	}
	q.enqueue(ctx, op)
}

// EnqueueCloseTopic queues archiving of one conversation thread. The id is
// stable per conversation×channel, so the reconciler re-enqueuing it on every
// pass while the finalizer holds dedups instead of piling up.
func (q *OpQueue) EnqueueCloseTopic(ctx context.Context, ch *agentopsv1alpha1.Channel, threadID string, conv *state.ConversationRecord) {
	tid := threadID
	q.enqueue(ctx, &Op{
		ID: domain.CloseTopicOpID(conv.Name, conv.ID, ch.Name), Channel: ch.Name, Conversation: conv.Name, ConversationID: conv.ID, CorrelationID: conv.CorrelationID,
		Kind: domain.OpCloseTopic, ThreadID: &tid, channelType: ch.Spec.Adapter, stable: true,
	})
}

// EnqueueDeleteConversation tells one bound thread that its conversation is
// gone for good.
//
// The MESSAGE is composed here and rendered by the adapter, like every other
// message: the manager states what happened, and escaping, splitting and
// placement belong to whoever knows the transport. An adapter is free to ignore
// the text and express the ending structurally instead.
func (q *OpQueue) EnqueueDeleteConversation(ctx context.Context, ch *agentopsv1alpha1.Channel, threadID string, conv *state.ConversationRecord) {
	tid := threadID
	msg := domain.Notice("🗑 This conversation has been deleted, along with everything it recorded. " +
		"The thread stays here to read. A new message starts a NEW conversation — it will not continue this one.")
	q.enqueue(ctx, &Op{
		ID: domain.DeleteConversationOpID(conv.Name, conv.ID, ch.Name), Channel: ch.Name, Conversation: conv.Name, ConversationID: conv.ID, CorrelationID: conv.CorrelationID,
		Kind: domain.OpDeleteConversation, ThreadID: &tid, Message: &msg,
		channelType: ch.Spec.Adapter, stable: true,
	})
}

// Settled reports whether an op id has already completed within the local
// mirror's retained window (design D-10) — never the bus itself. Used by the
// close finalizer to tell "archived" from "never enqueued".
func (q *OpQueue) Settled(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.init()
	return q.settled[id]
}

// EnqueueMessage queues one semantic message. Fire-and-forget: the id is fresh
// each time, so sends are never suppressed by dedup.
//
// Callers pass a Message built by one of the kind constructors in message.go
// (Notice, Warn, AnswerMessage, RelayMessage, SignalMessage) — there is no
// string-valued form on purpose, because that is what let transport markup back
// into the manager.
//
// conv is nilable: a general-surface notice (command usage, an unwired-source
// warning) belongs to no conversation, so Conversation, ConversationID and
// CorrelationID all stay empty on its op rather than being guessed.
func (q *OpQueue) EnqueueMessage(ctx context.Context, ch *agentopsv1alpha1.Channel, conv *state.ConversationRecord, threadID *string, msg domain.Message) {
	q.enqueueMessage(ctx, opIdentity{id: q.nextSendID()}, ThreadTarget{Channel: ch, ThreadID: threadID}, ownerOf(conv), msg)
}

// EnqueueFarewell posts a conversation's closing notice with a STABLE id, so a
// close that is attempted more than once says goodbye exactly once.
//
// This is not hypothetical tidiness. The farewell is posted before the status
// write — deliberately, because a conversation whose thread simply stops is
// indistinguishable from a fault, so a lost farewell is worse than a repeated
// one — and a close whose status write FAILS is retried. A live smoke against a
// cluster whose CRD did not yet allow phase `Closed` put four farewells in one
// thread over seven hours of retries. An ephemeral id makes every retry a new
// message; a stable one makes them the same message.
//
// Keyed on the reopen count as well, for the same reason ensure-topic is: a
// conversation closed, reopened and closed again is owed a SECOND farewell, and
// a genuinely stable id would suppress it.
func (q *OpQueue) EnqueueFarewell(ctx context.Context, ch *agentopsv1alpha1.Channel,
	conv *state.ConversationRecord, threadID *string, msg domain.Message) {
	id := fmt.Sprintf("farewell:%s:%s:%d", conv.Name, ch.Name, conv.Reopens)
	q.enqueueMessage(ctx, opIdentity{id: id, stable: true}, ThreadTarget{Channel: ch, ThreadID: threadID}, ownerOf(conv), msg)
}

// EnqueueReopenNotice announces that a conversation is live again, on every
// bound thread.
//
// The MANAGER says this, not each adapter. A closing thread already gets a
// farewell from here, and a reopen is the same kind of fact — so synthesizing
// it adapter-side would put it on whichever surface happened to implement it
// and leave the others with a thread that silently starts working again. It is
// also the rule: the manager composes meaning, adapters compose presentation.
//
// Stable per reopen, so reconciliation may re-derive it on every pass and it
// still lands once — and a SECOND reopen gets its own.
func (q *OpQueue) EnqueueReopenNotice(ctx context.Context, ch *agentopsv1alpha1.Channel,
	conv *state.ConversationRecord, threadID *string, msg domain.Message) {
	id := fmt.Sprintf("reopened:%s:%s:%d", conv.Name, ch.Name, conv.Reopens)
	q.enqueueMessage(ctx, opIdentity{id: id, stable: true}, ThreadTarget{Channel: ch, ThreadID: threadID}, ownerOf(conv), msg)
}

// EnqueueEscalationMessage posts the digest an `escalate` call supplied as the
// opening message of a newly-bound escalation thread (design D-D).
//
// The ensure-topic enqueue and the topic actually existing (an adapter
// completing it with a thread id) are two different moments, so this is a
// SEPARATE op rather than data riding on ensure-topic — the reconciler calls
// it once a bound channel has a thread, exactly as it does for the reopen
// notice. Stable per conversation×channel×reopen count, so re-deriving it on
// every reconcile pass posts the digest once.
func (q *OpQueue) EnqueueEscalationMessage(ctx context.Context, ch *agentopsv1alpha1.Channel,
	conv *state.ConversationRecord, threadID *string, msg domain.Message) {
	id := fmt.Sprintf("escalate:%s:%s:%d", conv.Name, ch.Name, conv.Reopens)
	// A root escalates once per budget window, so a later escalation is a new
	// post. A record with no window keeps the original id, so an upgrade does
	// not repost an escalation already delivered.
	if conv.Budget != nil && conv.Budget.WindowStart != nil && conv.EscalatedAt != nil {
		id += fmt.Sprintf(":%d", conv.EscalatedAt.Unix())
	}
	q.enqueueMessage(ctx, opIdentity{id: id, stable: true}, ThreadTarget{Channel: ch, ThreadID: threadID}, ownerOf(conv), msg)
}

// EnqueueInputDelivery queues ONE input's delivery to ONE channel — the event
// card for something that woke the agent, or somebody's words relayed from the
// surface they were typed on. One queue call for both, because they are one
// delivery decided by one rule.
//
// Unlike an ordinary send its id is STABLE per conversation×input×channel, so
// the reconciler re-deriving it on every pass dedups against both the pending
// map and the recent window — exactly as ensure-topic already does. Without
// that, a conversation would repost its alert, and everything anyone said, on
// every reconcile.
func (q *OpQueue) EnqueueInputDelivery(ctx context.Context, to ThreadTarget,
	conv *state.ConversationRecord, inputID string, msg domain.Message) {

	q.enqueueMessage(ctx, opIdentity{id: domain.InputOpID(conv.Name, inputID, to.Channel.Name), stable: true}, to, ownerOf(conv), msg)
}

// EnqueueRunReply queues one run's answer on one channel. Its id is STABLE per
// conversation×channel×run, which is what makes the reply derivable: `/work/done`
// enqueues it on the fast path and reconciliation re-enqueues it for any bound
// thread still lacking a delivery marker, and the two dedup against each other
// through the bus's own pending/settled window.
//
// Ack and notice sends stay on the counter-based id: saying the same thing twice
// is correct when a user asked twice, and neither derives from CR state.
func (q *OpQueue) EnqueueRunReply(ctx context.Context, to ThreadTarget,
	conv *state.ConversationRecord, runID string, msg domain.Message) {

	q.enqueueMessage(ctx, opIdentity{id: domain.RunReplyOpID(conv.Name, to.Channel.Name, runID), stable: true}, to, ownerOf(conv), msg)
}

// ThreadTarget is where one thread entry goes: one channel, and the thread on
// it. A nil ThreadID is the channel's general surface.
type ThreadTarget struct {
	Channel  *agentopsv1alpha1.Channel
	ThreadID *string
}

// opOwner is the conversation an op belongs to, by name, identity and
// correlation key — all empty for a general-surface notice.
type opOwner struct{ name, id, correlation string }

// ownerOf names the conversation an op is for; nil is a general-surface
// notice, which belongs to none, so all three stay empty rather than being
// guessed.
func ownerOf(conv *state.ConversationRecord) opOwner {
	if conv == nil {
		return opOwner{}
	}
	return opOwner{name: conv.Name, id: conv.ID, correlation: conv.CorrelationID}
}

// opIdentity is an op's id and whether that id is DERIVED from CR state
// (stable) or fresh each time (ephemeral).
type opIdentity struct {
	id     string
	stable bool
}

// nextSendID is the id of the next fire-and-forget send.
func (q *OpQueue) nextSendID() string {
	q.mu.Lock()
	q.init()
	epoch := q.sendEpoch
	q.mu.Unlock()
	return domain.SendOpID(epoch, strconv.FormatInt(q.sendSeq.Add(1), 36))
}

func (q *OpQueue) enqueueMessage(ctx context.Context, ident opIdentity, to ThreadTarget, owner opOwner, msg domain.Message) {
	q.enqueue(ctx, &Op{
		ID: ident.id, Channel: to.Channel.Name, Conversation: owner.name, ConversationID: owner.id, CorrelationID: owner.correlation,
		Kind: domain.OpSend, ThreadID: to.ThreadID, Message: &msg, channelType: to.Channel.Spec.Adapter, stable: ident.stable,
	})
}

// opWire is the "out" family's one wire shape — never a separate package
// the way "conv"'s convtask is, because both producer (this file's own
// Enqueue* methods) and consumer (Claim, and Run's in-process handler) live
// in this one package. It omits Op's unexported bookkeeping fields (none of
// which encoding/json would carry anyway) and Op.ID itself, which is always
// the task's own CommandID — carrying it twice would let the two disagree.
type opWire struct {
	Channel        string                  `json:"channel"`
	Conversation   string                  `json:"conversation,omitempty"`
	ConversationID string                  `json:"conversationId,omitempty"`
	CorrelationID  string                  `json:"correlationId,omitempty"`
	Kind           domain.OpKind           `json:"kind"`
	ThreadID       *string                 `json:"threadId,omitempty"`
	Topic          *domain.TopicDescriptor `json:"topic,omitempty"`
	Message        *domain.Message         `json:"message,omitempty"`
	ChannelType    string                  `json:"channelType"`
}

// queue is the out.<channel> queue this op travels on.
func (o *Op) queue() command.Queue { return command.OutQueue(o.Channel) }

// encode is Submit's own Payload — never fails (a struct of strings/a
// pointer/a Message), so callers compose it inline.
func (o *Op) encode() []byte {
	b, _ := json.Marshal(opWire{
		Channel: o.Channel, Conversation: o.Conversation, ConversationID: o.ConversationID, CorrelationID: o.CorrelationID,
		Kind: o.Kind, ThreadID: o.ThreadID, Topic: o.Topic, Message: o.Message,
		ChannelType: o.channelType,
	})
	return b
}

// decodeOp is encode's inverse, Claim's and the in-process handler's own
// entry point: id is the task's CommandID, which the wire form never
// carries (see opWire's own doc comment).
func decodeOp(id string, raw []byte) (*Op, error) {
	var w opWire
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil, fmt.Errorf("decode channel op %s: %w", id, err)
	}
	return &Op{
		ID: id, Channel: w.Channel, Conversation: w.Conversation, ConversationID: w.ConversationID, CorrelationID: w.CorrelationID,
		Kind: w.Kind, ThreadID: w.ThreadID, Topic: w.Topic, Message: w.Message,
		channelType: w.ChannelType,
	}, nil
}

// enqueue submits op onto its own out.<channel> queue (design D-5),
// updates the local mirror from the task the bus handed back, and emits the
// "enqueued" activity hop exactly once per actually-new submission —
// never for one the bus suppressed as a dedup (design D-4), matching the
// old in-memory queue's own "a dedup that silently suppresses the op emits
// nothing" rule (the console renders an enqueue as "sent, unconfirmed"
// until completion, and a suppressed one is neither).
//
// A LOCAL success-forever check runs BEFORE the bus is ever asked (see the
// mirror's own doc comment on OpQueue.settled): design D-5 declares
// out.deleteConversation's own DedupWindow as 0 ("delete of a conversation
// that is already gone succeeds" — a deliberate, conformance-tested
// choice, commandbus/inventory.go), which means the BUS alone would offer
// NO suppression at all for a resubmit made the instant after success —
// exactly what finalizeClose's own "enqueue every pass, then check
// Pending" (conversation_controller.go) does. Measured by this change's
// own test suite: without this, a conversation whose adapter acked
// delete-conversation at once never looked settled for even one
// reconcile pass, because the very next enqueue manufactured a brand new,
// unsettled task before anyone could observe the old one's success. The
// old in-memory queue's own "recent" map had exactly this property (an id
// stayed in it until the 512-entry ring evicted it, success or dead
// alike) — restoring it, but SUCCESS ONLY: a Dead task must never be
// hidden behind a local cache the design went to some trouble to make the
// BUS own instead (the 2026-08-13 incident, Complete's own doc comment).
func (q *OpQueue) enqueue(ctx context.Context, op *Op) {
	q.mu.Lock()
	alreadySucceeded := q.settled[op.ID]
	q.mu.Unlock()
	if alreadySucceeded {
		return
	}

	before := time.Now()
	task, err := q.Transport.Submit(ctx, command.SubmitRequest{
		Queue:     op.queue(),
		Kind:      domain.OutKind(op.Kind, op.stable),
		CommandID: command.CommandID(op.ID),
		Key:       domain.OutKey(op.Conversation),
		Payload:   op.encode(),
	})
	if err != nil {
		log.FromContext(ctx).Error(err, "enqueue channel op", "op", op.ID, "kind", op.Kind, "channel", op.Channel)
		return
	}
	q.noteChannel(op.Channel, op.channelType)
	q.markFromState(op.ID, task.State)
	if task.SubmittedAt.Before(before) {
		return // deduped by the bus -- see this method's own doc comment
	}

	// Enqueued is INTENT, not delivery. The console renders this edge as "sent,
	// unconfirmed" until a channel.op.completed arrives.
	q.Activity.Emit(activity.Event{
		Kind:         activity.KindChannelOpEnqueued,
		From:         opOriginNode(op),
		To:           activity.Node(activity.NodeChannel, op.Channel),
		Conversation: op.Conversation, OpID: op.ID, Code: string(op.Kind), Detail: op.Channel,
	})
}
