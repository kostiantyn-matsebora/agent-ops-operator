package handler

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/test/peers"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/kube"
)

// assignRuntimeUIDs gives every pre-seeded fixture a UID derived from its own Name
// when it carries none — the fake client, unlike a real apiserver, never
// mints one for an object seeded through WithRuntimeObjects. conversation-
// identity moved CausedBy.Parent and the pod label agentops.dev/
// conversation-id to the parent/conversation's ID, and most fixtures in
// this package still write a CausedBy.Parent or build a pod keyed on the
// other side's Name — the trivial, legitimate case the design permits,
// where a test does not care whether the two differ. A test that DOES care
// sets a distinct UID itself, which this never overrides.
func assignRuntimeUIDs(objs []runtime.Object) {
	for _, o := range objs {
		if mo, ok := o.(metav1.Object); ok && mo.GetUID() == "" {
			mo.SetUID(types.UID(mo.GetName()))
		}
	}
}

func fakeClaimClient(t *testing.T, objs ...runtime.Object) *fake.ClientBuilder {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	assignRuntimeUIDs(objs)
	return fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).WithRuntimeObjects(objs...)
}

const claimTestNS = "ns-a"

// claimStore is the kube backend over the fake client: the unit tests seed
// Conversation objects the way the apiserver holds them and the reconciler
// reaches them through the store, as it does in the manager.
func claimStore(c client.WithWatch) state.Collection[state.ConversationRecord] {
	coll, err := kube.Open(c, claimTestNS, kube.ConversationLayout())
	if err != nil {
		panic(err)
	}
	return coll
}

// claimRunsCollection is the Runs half of the same backend.
func claimRunsCollection(c client.WithWatch) state.Appended[state.ConversationRecord, state.Run] {
	runs, err := kube.OpenAppended(c, claimTestNS, kube.RunsLayout())
	if err != nil {
		panic(err)
	}
	return runs
}

func claimRec(t *testing.T, store state.Collection[state.ConversationRecord], name string) *state.ConversationRecord {
	t.Helper()
	rec, _, err := store.Get(context.Background(), state.Key(name))
	if err != nil {
		t.Fatalf("read record %q: %v", name, err)
	}
	return &rec
}

func claimRuns(t *testing.T, runs state.Appended[state.ConversationRecord, state.Run], name string) []state.Run {
	t.Helper()
	got, err := runs.List(context.Background(), state.Key(name))
	if err != nil {
		t.Fatalf("read runs of %q: %v", name, err)
	}
	return got
}

func claimTestConv(name string) *agentopsv1alpha1.Conversation {
	return &agentopsv1alpha1.Conversation{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: claimTestNS},
	}
}

// async-command-bus design D-11: status.threads[].claim is retired.
// ensureTopics dispatches unconditionally on every pass; it is
// EnqueueEnsureTopic's own stable per-conversation×channel CommandID that
// the BUS dedups a resubmission against, not a reconciler-level claim. A
// second pass before the first op is even claimed must not have dispatched
// a second one, and the binding must never carry a claim at all.
func TestEnsureTopicsDispatchesUnconditionallyDedupedByTheBus(t *testing.T) {
	conv := claimTestConv("conv-1")
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "c1"}}
	ch := &agentopsv1alpha1.Channel{ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: claimTestNS}}
	ch.Spec.Adapter = "slack"
	c := fakeClaimClient(t, conv, ch).Build()
	r := claimPeers(t, &ConversationReconciler{Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c), Namespaces: kernel.Namespaces{Control: claimTestNS, Conversations: claimTestNS}, ReplicaIdentity: "me"})

	rec := claimRec(t, r.Conversations, "conv-1")
	if pending, err := r.ensureTopics(context.Background(), rec); err != nil || !pending {
		t.Fatalf("pending=%v err=%v, want pending on the first pass", pending, err)
	}
	if pending, err := r.ensureTopics(context.Background(), rec); err != nil || !pending {
		t.Fatalf("pending=%v err=%v, want still pending on the second pass (no thread landed yet)", pending, err)
	}

	if claimOp(claimQueueOf(r), "slack") == nil {
		t.Fatal("the first pass's op must be claimable")
	}
	if op := claimOp(claimQueueOf(r), "slack"); op != nil {
		t.Fatalf("a second pass must not have dispatched a second op — the bus must have deduped it: %+v", op)
	}

	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: claimTestNS, Name: "conv-1"}, &got); err != nil {
		t.Fatal(err)
	}
	if binding := got.Status.Thread("c1"); binding != nil && binding.Claim != nil {
		t.Fatalf("status.threads[].claim must never be written, got %+v", binding.Claim)
	}
}

// Even a DIFFERENT replica identity reconciling makes no difference now —
// there is no claim ownership left to contest. Both passes dispatch through
// the SAME bus, which is what dedups them, independent of who is "the
// leader".
func TestEnsureTopicsDispatchIsIndifferentToReplicaIdentity(t *testing.T) {
	conv := claimTestConv("conv-1")
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "c1"}}
	ch := &agentopsv1alpha1.Channel{ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: claimTestNS}}
	ch.Spec.Adapter = "slack"
	c := fakeClaimClient(t, conv, ch).Build()
	bus := memory.Open()
	ops := &channelshandler.OpQueue{Registry: channelshandler.NewRegistry(), Transport: bus}

	p := peersOver(t, peerWorld{c: c, ns: claimTestNS, q: ops, store: claimStore(c), runs: claimRunsCollection(c), rt: runtimes.Config{}})
	leaderA := &ConversationReconciler{Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c), Namespaces: kernel.Namespaces{Control: claimTestNS, Conversations: claimTestNS}, ReplicaIdentity: "leader-a", Ops: NewOutbox(p), Peers: p}
	leaderB := &ConversationReconciler{Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c), Namespaces: kernel.Namespaces{Control: claimTestNS, Conversations: claimTestNS}, ReplicaIdentity: "leader-b", Ops: NewOutbox(p), Peers: p}

	rec := claimRec(t, leaderA.Conversations, "conv-1")
	if _, err := leaderA.ensureTopics(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if _, err := leaderB.ensureTopics(context.Background(), rec); err != nil {
		t.Fatal(err)
	}

	if claimOp(ops, "slack") == nil {
		t.Fatal("one op must be claimable, from whichever replica dispatched it")
	}
	if op := claimOp(ops, "slack"); op != nil {
		t.Fatalf("the second replica's pass must not have added a second op: %+v", op)
	}
}

// ensureTopics carries the archived thread's old id as a hint on reopen —
// an adapter that honours it continues where the thread left off.
func TestEnsureTopicsCarriesThePreviousThreadIDOnReopen(t *testing.T) {
	conv := claimTestConv("conv-1")
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "c1"}}
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "c1", ThreadID: "old-thread"}}
	conv.Status.ThreadsArchived = []string{"c1"}
	ch := &agentopsv1alpha1.Channel{ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: claimTestNS}}
	ch.Spec.Adapter = "slack"
	c := fakeClaimClient(t, conv, ch).Build()
	r := claimPeers(t, &ConversationReconciler{Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c), Namespaces: kernel.Namespaces{Control: claimTestNS, Conversations: claimTestNS}, ReplicaIdentity: "me"})

	pending, err := r.ensureTopics(context.Background(), claimRec(t, r.Conversations, "conv-1"))
	if err != nil || !pending {
		t.Fatalf("pending=%v err=%v, want pending", pending, err)
	}

	op := claimOp(claimQueueOf(r), "slack")
	if op == nil || op.Topic == nil || op.Topic.PreviousThreadID != "old-thread" {
		t.Fatalf("op = %+v, want a topic descriptor naming the previous thread", op)
	}
}

// A binding with no ThreadID yet — carrying only a Claim, which a
// pre-upgrade replica could still have written before async-command-bus
// design D-11 retired it (this reconciler itself never writes one any
// more; the field here models leftover state, and is otherwise ignored).
// the fan-out must not treat it as a topic to deliver into: doing so
// would hand the adapter an empty thread id, which parks the reply on a
// channel-level pseudo-thread and marks it delivered PERMANENTLY — the real
// thread ensureTopics creates moments later would never receive the answer.
func TestFanOutThreadRunReplySkipsAClaimOnlyPlaceholder(t *testing.T) {
	conv := claimTestConv("conv-1")
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "c1"}}
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{
		Channel: "c1",
		Claim:   &agentopsv1alpha1.OpClaim{Holder: "me", ClaimedAt: metav1.Time{Time: time.Now()}},
	}}
	conv.Status.Runs = []agentopsv1alpha1.RunStatus{{
		RunID: "run-1", Status: "succeeded", Result: "the answer", DeliveryTracked: true,
	}}
	ch := &agentopsv1alpha1.Channel{ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: claimTestNS}}
	ch.Spec.Adapter = "slack"
	c := fakeClaimClient(t, conv, ch).Build()
	r := claimPeers(t, &ConversationReconciler{Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c), Namespaces: kernel.Namespaces{Control: claimTestNS, Conversations: claimTestNS}})

	rec := claimRec(t, r.Conversations, "conv-1")
	r.fanOutThread(context.Background(), rec, claimRuns(t, r.Runs, "conv-1"))

	if op := claimOp(claimQueueOf(r), "slack"); op != nil {
		t.Fatalf("a claim-only binding must not be delivered into: %+v", op)
	}
	cond := rec.FindCondition(ConditionDeliveryPending)
	if cond == nil || cond.Status != state.ConditionTrue {
		t.Fatalf("condition = %+v, want DeliveryPending=True — the answer is still owed", cond)
	}
}

// Once the thread is real, the same run delivers normally.
func TestFanOutThreadRunReplyDeliversOnceTheThreadIsReal(t *testing.T) {
	conv := claimTestConv("conv-1")
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "c1"}}
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "c1", ThreadID: "t1"}}
	conv.Status.Runs = []agentopsv1alpha1.RunStatus{{
		RunID: "run-1", Status: "succeeded", Result: "the answer", DeliveryTracked: true,
	}}
	ch := &agentopsv1alpha1.Channel{ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: claimTestNS}}
	ch.Spec.Adapter = "slack"
	c := fakeClaimClient(t, conv, ch).Build()
	r := claimPeers(t, &ConversationReconciler{Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c), Namespaces: kernel.Namespaces{Control: claimTestNS, Conversations: claimTestNS}})

	rec := claimRec(t, r.Conversations, "conv-1")
	r.fanOutThread(context.Background(), rec, claimRuns(t, r.Runs, "conv-1"))

	if claimOp(claimQueueOf(r), "slack") == nil {
		t.Fatal("a bound real thread must get the reply enqueued")
	}
}

// markDelivered writes the run marker and then the thread's note; a crash
// between them leaves a delivered run with a note still naming it. The
// reconciler backstop — the only pass that visits an already-delivered run —
// must settle that note, without sending again, and must leave a note naming a
// different (genuinely owed) run alone.
func TestFanOutThreadRunReplySettlesANoteLeftByACrashAfterTheRunMarker(t *testing.T) {
	for _, tc := range []struct {
		name, note, wantNote string
	}{
		{"note names the delivered run", "run-1", ""},
		{"note names a different owed run", "run-2", "run-2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conv := claimTestConv("conv-1")
			conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "c1"}}
			conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "c1", ThreadID: "t1", UndeliveredReply: tc.note}}
			conv.Status.Runs = []agentopsv1alpha1.RunStatus{{
				RunID: "run-1", Status: "succeeded", Result: "the answer", DeliveryTracked: true,
				Delivered: []string{"c1"},
			}}
			ch := &agentopsv1alpha1.Channel{ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: claimTestNS}}
			ch.Spec.Adapter = "slack"
			c := fakeClaimClient(t, conv, ch).Build()
			r := claimPeers(t, &ConversationReconciler{Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c), Namespaces: kernel.Namespaces{Control: claimTestNS, Conversations: claimTestNS}})

			rec := claimRec(t, r.Conversations, "conv-1")
			r.fanOutThread(context.Background(), rec, claimRuns(t, r.Runs, "conv-1"))

			if op := claimOp(claimQueueOf(r), "slack"); op != nil {
				t.Fatalf("a delivered run must not be sent again: %+v", op)
			}
			if b := claimRec(t, r.Conversations, "conv-1").Thread("c1"); b == nil || b.UndeliveredReply != tc.wantNote {
				t.Fatalf("note = %+v, want %q", b, tc.wantNote)
			}
		})
	}
}

// A run's reply is enqueued ahead of an input that arrived after the run
// finished, even though the input sits earlier in the record: a
// channel's ops are claimed in enqueue order, so the thread reads the answer
// before the hand-back its own turn caused.
func TestRunReplyIsEnqueuedBeforeAnInputReceivedAfterItFinished(t *testing.T) {
	finished := time.Now().Add(-time.Minute)
	conv := claimTestConv("conv-1")
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "c1"}}
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "c1", ThreadID: "t1"}}
	fin := metav1.NewTime(finished)
	conv.Status.Runs = []agentopsv1alpha1.RunStatus{{
		RunID: "run-1", Status: "succeeded", Result: "the analysis", DeliveryTracked: true, FinishedAt: &fin,
	}}
	ch := &agentopsv1alpha1.Channel{ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: claimTestNS}}
	ch.Spec.Adapter = "slack"
	c := fakeClaimClient(t, conv, ch).Build()
	r := claimPeers(t, &ConversationReconciler{Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c), Namespaces: kernel.Namespaces{Control: claimTestNS, Conversations: claimTestNS},
		Inputs: &inputqueue.Queue{Bus: memory.Open()}})
	handBack := state.InputItem{
		ID: "move-per-turn:conv-1:run-1", Type: state.InputReply, Payload: "decide a move",
		ReceivedAt: finished.Add(time.Second),
		Origin:     &state.InputOrigin{Kind: state.OriginManager, Name: "move-per-turn"},
	}
	if err := r.Inputs.Submit(context.Background(), "conv-1", handBack.ID, handBack, nil); err != nil {
		t.Fatal(err)
	}

	rec := claimRec(t, r.Conversations, "conv-1")
	runs := claimRuns(t, r.Runs, "conv-1")
	r.fanOutThread(context.Background(), rec, runs)

	first := claimOp(claimQueueOf(r), "slack")
	if first == nil || !strings.HasPrefix(first.ID, "send:") {
		t.Fatalf("the run's reply must be claimed first, got %+v", first)
	}
	claimQueueOf(r).Complete(context.Background(), first.ID, channelsdomain.OpResult{})
	second := claimOp(claimQueueOf(r), "slack")
	if second == nil || !strings.HasPrefix(second.ID, "input:") {
		t.Fatalf("the hand-back input must follow the reply, got %+v", second)
	}
}

// claimPeers wires r's channel operations and peer modules over a fresh op
// queue on its own memory bus.
func claimPeers(t *testing.T, r *ConversationReconciler) *ConversationReconciler {
	t.Helper()
	q := &channelshandler.OpQueue{Registry: channelshandler.NewRegistry(), Transport: memory.Open()}
	p := peersOver(t, peerWorld{c: r.Client, ns: claimTestNS, q: q, store: r.Conversations, runs: r.Runs, rt: runtimes.Config{}},
		func(c *peers.Config) { c.Inputs = r.Inputs })
	r.Ops, r.Peers = NewOutbox(p), p
	claimQueues.Store(r, q)
	return r
}

// claimQueues keeps the op queue each claimPeers reconciler enqueues into, so a
// test claims the ops the way an adapter would.
var claimQueues sync.Map

func claimQueueOf(r *ConversationReconciler) *channelshandler.OpQueue {
	q, _ := claimQueues.Load(r)
	return q.(*channelshandler.OpQueue)
}
