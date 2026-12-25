package chat

import (
	"context"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"

	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// markDelivered is two writes (the run's delivery marker, then the thread's
// undelivered-reply note) where it used to be one patch. A crash between them
// leaves a run recorded delivered with the note still naming it. The delivery
// pass must tolerate that: no second send, the note settled.
func TestDeliveryPassToleratesACrashBetweenTheRunMarkerAndTheNote(t *testing.T) {
	ctx := context.Background()
	conv := testConv("conv-1")
	conv.Namespace = testNS
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "c1"}}
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "c1", ThreadID: "t1", UndeliveredReply: "run-1"}}
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(conv, nsChannel("c1", "slack")).Build()
	store := newTestStore(c)
	testRuns := newTestRuns(c)
	q := &OpQueue{Conversations: store, Runs: testRuns, Registry: NewRegistry(), Transport: testBus()}
	r := &Router{Client: c, Reader: c, Conversations: store, Runs: testRuns, Blobs: newTestBlobs(c), Namespaces: kernel.Namespaces{Control: testNS, Conversations: testNS}, Ops: q}

	if err := testRuns.Append(ctx, "conv-1", state.Run{RunID: "run-1", Status: "ok", DeliveryTracked: true}); err != nil {
		t.Fatal(err)
	}
	// The first write lands; the process dies before the second.
	if err := testRuns.Grow(ctx, "conv-1", "run-1", state.Run{Delivered: []string{"c1"}}); err != nil {
		t.Fatal(err)
	}

	r.FanOutThread(ctx, recOf(t, store, "conv-1"))

	if ops := drain(q, "slack"); len(ops) != 0 {
		t.Fatalf("a reply recorded delivered must not be sent again, got %+v", ops)
	}
	after := recOf(t, store, "conv-1")
	if b := after.Thread("c1"); b == nil || b.UndeliveredReply != "" {
		t.Fatalf("the delivery pass must settle the note naming a delivered reply, got %+v", b)
	}
	runs, err := testRuns.List(ctx, "conv-1")
	if err != nil || len(runs) != 1 || !runs[0].DeliveredTo("c1") {
		t.Fatalf("the run must stay recorded delivered: %+v, %v", runs, err)
	}
}

// The mirror image: the run marker write never landed. The reply is still owed
// and the pass re-derives it, so a crash before either write loses nothing.
func TestDeliveryPassResendsAReplyWhoseRunMarkerNeverLanded(t *testing.T) {
	ctx := context.Background()
	conv := testConv("conv-1")
	conv.Namespace = testNS
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "c1"}}
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "c1", ThreadID: "t1", UndeliveredReply: "run-1"}}
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(conv, nsChannel("c1", "slack")).Build()
	store := newTestStore(c)
	testRuns := newTestRuns(c)
	q := &OpQueue{Conversations: store, Runs: testRuns, Registry: NewRegistry(), Transport: testBus()}
	r := &Router{Client: c, Reader: c, Conversations: store, Runs: testRuns, Blobs: newTestBlobs(c), Namespaces: kernel.Namespaces{Control: testNS, Conversations: testNS}, Ops: q}
	if err := testRuns.Append(ctx, "conv-1", state.Run{RunID: "run-1", Status: "ok", DeliveryTracked: true}); err != nil {
		t.Fatal(err)
	}

	r.FanOutThread(ctx, recOf(t, store, "conv-1"))

	if ops := drain(q, "slack"); len(ops) != 1 {
		t.Fatalf("an undelivered reply must be re-derived, got %+v", ops)
	}
	if b := recOf(t, store, "conv-1").Thread("c1"); b == nil || b.UndeliveredReply != "run-1" {
		t.Fatalf("the note must stay until delivery completes, got %+v", b)
	}
}

// A delivered reply settles only the note that names it. A note naming an older
// run is a reply still owed to the thread.
func TestMarkDeliveredLeavesANoteNamingAnotherRun(t *testing.T) {
	ctx := context.Background()
	conv := testConv("conv-1")
	conv.Namespace = testNS
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "c1", ThreadID: "t1", UndeliveredReply: "run-1"}}
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(conv).Build()
	store := newTestStore(c)
	testRuns := newTestRuns(c)
	q := &OpQueue{Conversations: store, Runs: testRuns, Registry: NewRegistry(), Transport: testBus()}
	for _, id := range []string{"run-1", "run-2"} {
		if err := testRuns.Append(ctx, "conv-1", state.Run{RunID: id, Status: "ok"}); err != nil {
			t.Fatal(err)
		}
	}

	if err := q.markDelivered(ctx, &Op{ID: RunReplyOpID("conv-1", "c1", "run-2"), Conversation: "conv-1", Channel: "c1"}); err != nil {
		t.Fatal(err)
	}
	if b := recOf(t, store, "conv-1").Thread("c1"); b == nil || b.UndeliveredReply != "run-1" {
		t.Fatalf("run-2 delivered must not clear the note naming run-1, got %+v", b)
	}
	if err := q.markDelivered(ctx, &Op{ID: RunReplyOpID("conv-1", "c1", "run-1"), Conversation: "conv-1", Channel: "c1"}); err != nil {
		t.Fatal(err)
	}
	if b := recOf(t, store, "conv-1").Thread("c1"); b == nil || b.UndeliveredReply != "" {
		t.Fatalf("run-1 delivered must clear the note naming it, got %+v", b)
	}
}
