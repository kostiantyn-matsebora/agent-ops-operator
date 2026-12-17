package controller

import (
	"context"
	"errors"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namespace"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// TestTopicDescriptorNamesTheQueuedInputsOrigin pins the live-path fix:
// design conversation-inputs-on-convoy-queues means nothing writes
// conv.Inputs any more, so a brand-new conversation's topic must still be
// named after the input that opened it by reading the BUS (the still-
// queued head), not the legacy record, which would always be empty for a
// conversation created after this release.
func TestTopicDescriptorNamesTheQueuedInputsOrigin(t *testing.T) {
	conv := claimTestConv("conv-1")
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "c1"}}
	ch := &agentopsv1alpha1.Channel{ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: claimTestNS}}
	ch.Spec.Adapter = "slack"
	c := fakeClaimClient(t, conv, ch).Build()
	bus := memory.Open()
	if _, err := convinput.Submit(context.Background(), bus, "conv-1", "i1", state.InputItem{
		ID: "i1", Type: state.InputTask, Payload: "disk is filling",
		Origin: &state.InputOrigin{Kind: state.OriginSignal, Name: "cron-nightly", SignalKind: "task"},
	}); err != nil {
		t.Fatalf("seed the queue: %v", err)
	}
	r := &ConversationReconciler{Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c),
		Namespaces: namespace.Namespaces{Control: claimTestNS, Conversations: claimTestNS},
		Bus:        bus, Ops: &chat.OpQueue{Registry: chat.NewRegistry(), Bus: bus}}

	rec := claimRec(t, r.Conversations, "conv-1")
	if _, err := r.ensureTopics(context.Background(), rec); err != nil {
		t.Fatal(err)
	}

	op := claimOp(r.Ops, "slack")
	if op == nil || op.Topic == nil {
		t.Fatal("ensureTopics must enqueue a topic descriptor")
	}
	if op.Topic.Source != "cron-nightly" || op.Topic.Kind != "task" {
		t.Fatalf("topic descriptor = %+v, want source/kind from the queued input's origin", op.Topic)
	}
}

// TestTopicDescriptorFallsBackToTheLegacyRecord is release N's own dual
// read (design D11): a record not yet reached by LegacyInputSweeper still
// names the topic after conv.Inputs, exactly as before this change.
func TestTopicDescriptorFallsBackToTheLegacyRecord(t *testing.T) {
	conv := claimTestConv("conv-1")
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "c1"}}
	conv.Spec.Inputs = []agentopsv1alpha1.InputItem{{ //nolint:staticcheck // the fixture deliberately seeds the legacy fallback this test pins
		ID: "i1", Type: agentopsv1alpha1.InputTask, Payload: "disk is filling",
		Origin: &agentopsv1alpha1.InputOrigin{Kind: agentopsv1alpha1.OriginSignal, Name: "cron-nightly", SignalKind: "task"},
	}}
	ch := &agentopsv1alpha1.Channel{ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: claimTestNS}}
	ch.Spec.Adapter = "slack"
	c := fakeClaimClient(t, conv, ch).Build()
	bus := memory.Open()
	r := &ConversationReconciler{Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c),
		Namespaces: namespace.Namespaces{Control: claimTestNS, Conversations: claimTestNS},
		Bus:        bus, Ops: &chat.OpQueue{Registry: chat.NewRegistry(), Bus: bus}}

	rec := claimRec(t, r.Conversations, "conv-1")
	if _, err := r.ensureTopics(context.Background(), rec); err != nil {
		t.Fatal(err)
	}

	op := claimOp(r.Ops, "slack")
	if op == nil || op.Topic == nil {
		t.Fatal("ensureTopics must enqueue a topic descriptor")
	}
	if op.Topic.Source != "cron-nightly" || op.Topic.Kind != "task" {
		t.Fatalf("topic descriptor = %+v, want source/kind from the legacy record's own input", op.Topic)
	}
}

// TestTopicDescriptorNamesTheInflightClaimedTasksOrigin covers
// firstOriginatingInflightInput (design conversation-inputs-on-convoy-
// queues): once an input is CLAIMED it is Running, not queued any more, so
// convinput.Waiting's own Peek can no longer see it — the bus's claimed task
// itself, decoded through conv.Inflight.TaskUID, is the only place its
// Origin still survives until the run reports.
func TestTopicDescriptorNamesTheInflightClaimedTasksOrigin(t *testing.T) {
	conv := claimTestConv("conv-1")
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "c1"}}
	ch := &agentopsv1alpha1.Channel{ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: claimTestNS}}
	ch.Spec.Adapter = "slack"

	bus := memory.Open()
	if _, err := convinput.Submit(context.Background(), bus, "conv-1", "i1", state.InputItem{
		ID: "i1", Type: state.InputTask, Payload: "disk is filling",
		Origin: &state.InputOrigin{Kind: state.OriginSignal, Name: "cron-nightly", SignalKind: "task"},
	}); err != nil {
		t.Fatalf("seed the queue: %v", err)
	}
	claimed, err := bus.Claim(context.Background(), convinput.Queue, "worker-1")
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	conv.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "run-1", TaskUID: claimed.UID, LeaseToken: claimed.Lease.Token}

	c := fakeClaimClient(t, conv, ch).Build()
	r := &ConversationReconciler{Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c),
		Namespaces: namespace.Namespaces{Control: claimTestNS, Conversations: claimTestNS},
		Bus:        bus, Ops: &chat.OpQueue{Registry: chat.NewRegistry(), Bus: bus}}

	rec := claimRec(t, r.Conversations, "conv-1")
	if _, err := r.ensureTopics(context.Background(), rec); err != nil {
		t.Fatal(err)
	}

	op := claimOp(r.Ops, "slack")
	if op == nil || op.Topic == nil {
		t.Fatal("ensureTopics must enqueue a topic descriptor")
	}
	if op.Topic.Source != "cron-nightly" || op.Topic.Kind != "task" {
		t.Fatalf("topic descriptor = %+v, want source/kind from the claimed task's own origin", op.Topic)
	}
}

// errTopicDescriptorPeekBoom is topicdescriptor_test.go's own bus-outage
// stand-in, distinct from peekFailingBus's shared errQueueErrorsBoom so a
// failure here is never mistaken for that file's own.
var errTopicDescriptorPeekBoom = errors.New("peek boom")

// topicDescriptorPeekFailingBus fails a Peek of the "in.conversation" queue
// specifically, forwarding every other queue (including the "out.<channel>"
// queue claimOp itself reads through) to the real bus it wraps — used to
// prove convinputWaitingItems folds a failed read into "nothing waiting"
// rather than propagating the error, so firstOriginatingInput still falls
// through to the next source.
type topicDescriptorPeekFailingBus struct{ commandbus.Bus }

func (b topicDescriptorPeekFailingBus) Peek(ctx context.Context, queue commandbus.Queue, limit int) ([]commandbus.Task, error) {
	if queue == convinput.Queue {
		return nil, errTopicDescriptorPeekBoom
	}
	return b.Bus.Peek(ctx, queue, limit)
}

// TestTopicDescriptorFallsBackToTheInflightTaskWhenTheQueueReadFails pins
// convinputWaitingItems's own fold: a bus outage reading what is still
// queued must not stop ensureTopics — it falls through to the inflight
// claimed task exactly as it would if nothing were queued at all.
func TestTopicDescriptorFallsBackToTheInflightTaskWhenTheQueueReadFails(t *testing.T) {
	conv := claimTestConv("conv-1")
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "c1"}}
	ch := &agentopsv1alpha1.Channel{ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: claimTestNS}}
	ch.Spec.Adapter = "slack"

	inner := memory.Open()
	if _, err := convinput.Submit(context.Background(), inner, "conv-1", "i1", state.InputItem{
		ID: "i1", Type: state.InputTask, Payload: "disk is filling",
		Origin: &state.InputOrigin{Kind: state.OriginSignal, Name: "cron-nightly", SignalKind: "task"},
	}); err != nil {
		t.Fatalf("seed the queue: %v", err)
	}
	claimed, err := inner.Claim(context.Background(), convinput.Queue, "worker-1")
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	conv.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "run-1", TaskUID: claimed.UID, LeaseToken: claimed.Lease.Token}
	bus := topicDescriptorPeekFailingBus{inner}

	c := fakeClaimClient(t, conv, ch).Build()
	r := &ConversationReconciler{Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c),
		Namespaces: namespace.Namespaces{Control: claimTestNS, Conversations: claimTestNS},
		Bus:        bus, Ops: &chat.OpQueue{Registry: chat.NewRegistry(), Bus: bus}}

	rec := claimRec(t, r.Conversations, "conv-1")
	if _, err := r.ensureTopics(context.Background(), rec); err != nil {
		t.Fatal(err)
	}

	op := claimOp(r.Ops, "slack")
	if op == nil || op.Topic == nil {
		t.Fatal("ensureTopics must enqueue a topic descriptor")
	}
	if op.Topic.Source != "cron-nightly" || op.Topic.Kind != "task" {
		t.Fatalf("topic descriptor = %+v, want the claimed task's own origin despite the failed queue read", op.Topic)
	}
}

// TestFirstOriginatingInflightInputReturnsNilWhenTheTaskIsGone covers its
// own GetTask error branch: a claimed task the bus no longer has a record
// of (settled, or its lease long gone) must read as "no origin", never
// propagate the read failure into topicDescriptor.
func TestFirstOriginatingInflightInputReturnsNilWhenTheTaskIsGone(t *testing.T) {
	conv := claimTestConv("conv-1")
	conv.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "run-1", TaskUID: "no-such-task"}
	c := fakeClaimClient(t, conv).Build()
	r := &ConversationReconciler{Bus: memory.Open()}

	rec := claimRec(t, claimStore(c), "conv-1")
	if item := r.firstOriginatingInflightInput(context.Background(), rec); item != nil {
		t.Fatalf("firstOriginatingInflightInput = %+v, want nil for an unknown task uid", item)
	}
}

// TestFirstOriginatingInflightInputReturnsNilOnAnUndecodablePayload covers
// its own convinput.Decode error branch: a claimed task whose payload is
// not this queue's wire format must read as "no origin" too, rather than
// fail topicDescriptor outright.
func TestFirstOriginatingInflightInputReturnsNilOnAnUndecodablePayload(t *testing.T) {
	conv := claimTestConv("conv-1")
	c := fakeClaimClient(t, conv).Build()
	bus := memory.Open()
	task, err := bus.Submit(context.Background(), commandbus.SubmitRequest{
		Queue: convinput.Queue, CommandID: "cmd-undecodable", Key: "conv-1", Payload: []byte("not json"),
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	conv.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "run-1", TaskUID: task.UID}
	r := &ConversationReconciler{Bus: bus}

	rec := claimRec(t, claimStore(c), "conv-1")
	if item := r.firstOriginatingInflightInput(context.Background(), rec); item != nil {
		t.Fatalf("firstOriginatingInflightInput = %+v, want nil for an undecodable payload", item)
	}
}
