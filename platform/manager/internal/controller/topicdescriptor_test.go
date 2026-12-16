package controller

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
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
