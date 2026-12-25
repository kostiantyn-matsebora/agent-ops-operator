package handler

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	commandbusmemory "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

func testChannel(name, typ string) *agentopsv1alpha1.Channel {
	ch := &agentopsv1alpha1.Channel{}
	ch.Name = name
	ch.Spec.Adapter = typ
	return ch
}

func testConv(name string) *agentopsv1alpha1.Conversation {
	c := &agentopsv1alpha1.Conversation{}
	c.Name = name
	c.UID = types.UID("uid-" + name)
	c.Spec.Title = "t: " + name
	return c
}

// finishEnsureTopic's two error branches -- an adapter that reported it
// could not create a topic at all, and one that reported success but no
// thread id -- were untouched by any test before this: neither TopicReady
// condition it writes had ever been asserted.
func TestTryFinishEnsureTopicRecordsAnAdapterError(t *testing.T) {
	conv := testConv("conv-1")
	conv.Namespace = testNS
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(conv).Build()
	q := &OpQueue{Conversations: newTestStore(c), Registry: NewRegistry()}

	err := q.finishEnsureTopic(context.Background(),
		&Op{Conversation: "conv-1", Channel: "c1"}, domain.OpResult{Error: "rate limited"})
	if err == nil || !strings.Contains(err.Error(), "rate limited") {
		t.Fatalf("err=%v, want an error naming the adapter's own message", err)
	}

	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(conv), &got); err != nil {
		t.Fatal(err)
	}
	cond := apimeta.FindStatusCondition(got.Status.Conditions, ConditionTopicReady)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "AdapterError" {
		t.Fatalf("condition = %+v, want False/AdapterError", cond)
	}
	if !strings.Contains(cond.Message, "rate limited") {
		t.Fatalf("message = %q, want the adapter's reason", cond.Message)
	}
}

func TestTryFinishEnsureTopicRecordsAMissingThreadID(t *testing.T) {
	conv := testConv("conv-1")
	conv.Namespace = testNS
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(conv).Build()
	q := &OpQueue{Conversations: newTestStore(c), Registry: NewRegistry()}

	err := q.finishEnsureTopic(context.Background(),
		&Op{Conversation: "conv-1", Channel: "c1"}, domain.OpResult{})
	if err == nil || !strings.Contains(err.Error(), "without a thread id") {
		t.Fatalf("err=%v, want an error naming the missing thread id", err)
	}

	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(conv), &got); err != nil {
		t.Fatal(err)
	}
	cond := apimeta.FindStatusCondition(got.Status.Conditions, ConditionTopicReady)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "AdapterError" {
		t.Fatalf("condition = %+v, want False/AdapterError", cond)
	}
}

// A brand new thread — no binding at all for the channel yet — is appended
// rather than updated in place. This is distinct from the claim-only
// placeholder case finishEnsureTopic also treats as "new": here there is
// nothing on the conversation for this channel to begin with.
func TestTryFinishEnsureTopicAppendsABindingWhenNoneExistedAtAll(t *testing.T) {
	conv := testConv("conv-1")
	conv.Namespace = testNS
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(conv).Build()
	q := &OpQueue{Conversations: newTestStore(c), Registry: NewRegistry()}

	err := q.finishEnsureTopic(context.Background(),
		&Op{Conversation: "conv-1", Channel: "c1"}, domain.OpResult{ThreadID: "t1"})
	if err != nil {
		t.Fatalf("err=%v, want success", err)
	}

	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(conv), &got); err != nil {
		t.Fatal(err)
	}
	binding := got.Status.Thread("c1")
	if binding == nil || binding.ThreadID != "t1" || !binding.ReadTracked {
		t.Fatalf("binding = %+v, want a new tracked thread t1", binding)
	}
	if binding.Claim != nil {
		t.Fatalf("a completed op must not leave a claim behind: %+v", binding.Claim)
	}
}

// A REOPEN: the channel already carries an archived thread, and whatever the
// adapter returns becomes the thread now, with the claim cleared the same way
// the brand-new path does.
func TestTryFinishEnsureTopicReestablishesAnArchivedThread(t *testing.T) {
	conv := testConv("conv-1")
	conv.Namespace = testNS
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "c1", ThreadID: "old-thread"}}
	conv.Status.ThreadsArchived = []string{"c1"}
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(conv).Build()
	q := &OpQueue{Conversations: newTestStore(c), Registry: NewRegistry()}

	err := q.finishEnsureTopic(context.Background(),
		&Op{Conversation: "conv-1", Channel: "c1"}, domain.OpResult{ThreadID: "new-thread"})
	if err != nil {
		t.Fatalf("err=%v, want success", err)
	}

	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(conv), &got); err != nil {
		t.Fatal(err)
	}
	binding := got.Status.Thread("c1")
	if binding == nil || binding.ThreadID != "new-thread" {
		t.Fatalf("binding = %+v, want the re-established thread id", binding)
	}
	if binding.Claim != nil {
		t.Fatalf("a completed reopen must not leave a claim behind: %+v", binding.Claim)
	}
	for _, c := range got.Status.ThreadsArchived {
		if c == "c1" {
			t.Fatalf("a re-established thread must no longer be archived: %+v", got.Status.ThreadsArchived)
		}
	}
}

// markUndelivered is the observable half of a failed run-reply send: the
// binding alone says a thread looks empty for a reason, from the object
// itself.
func TestMarkUndeliveredRecordsTheRunOnTheChannelsBinding(t *testing.T) {
	conv := testConv("conv-1")
	conv.Namespace = testNS
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "c1", ThreadID: "t1"}}
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(conv).Build()
	q := &OpQueue{Conversations: newTestStore(c), Registry: NewRegistry()}

	op := &Op{ID: domain.RunReplyOpID("conv-1", "c1", "run-1"), Conversation: "conv-1", Channel: "c1"}
	if err := q.markUndelivered(context.Background(), op); err != nil {
		t.Fatal(err)
	}

	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(conv), &got); err != nil {
		t.Fatal(err)
	}
	if binding := got.Status.Thread("c1"); binding == nil || binding.UndeliveredReply != "run-1" {
		t.Fatalf("binding = %+v, want UndeliveredReply = run-1", binding)
	}
}

// No binding for the channel yet means there is nothing to mark against —
// markUndelivered must not invent one, unlike setClaim.
func TestMarkUndeliveredIsANoOpWithNoBindingYet(t *testing.T) {
	conv := testConv("conv-1")
	conv.Namespace = testNS
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(conv).Build()
	q := &OpQueue{Conversations: newTestStore(c), Registry: NewRegistry()}

	op := &Op{ID: domain.RunReplyOpID("conv-1", "c1", "run-1"), Conversation: "conv-1", Channel: "c1"}
	if err := q.markUndelivered(context.Background(), op); err != nil {
		t.Fatal(err)
	}

	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(conv), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Status.Threads) != 0 {
		t.Fatalf("no binding must be created: %+v", got.Status.Threads)
	}
}

// A conversation gone by the time the mark is attempted (deleted between the
// send and its completion) is tolerated, exactly as markThreadArchived
// tolerates it.
func TestMarkUndeliveredToleratesAMissingConversation(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).Build()
	q := &OpQueue{Conversations: newTestStore(c), Registry: NewRegistry()}

	op := &Op{ID: domain.RunReplyOpID("conv-1", "c1", "run-1"), Conversation: "conv-1", Channel: "c1"}
	if err := q.markUndelivered(context.Background(), op); err != nil {
		t.Fatalf("a missing conversation must not error: %v", err)
	}
}

// A non-conflict error writing the undelivered marker is returned rather
// than retried — and Complete only logs it, since Complete's own res.Error
// branch has already decided to Fail the bus task regardless.
func TestMarkUndeliveredReturnsANonConflictPatchError(t *testing.T) {
	conv := testConv("conv-1")
	conv.Namespace = testNS
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "c1", ThreadID: "t1"}}
	boom := errors.New("boom")
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(conv).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, cli client.Client, subResourceName string,
				obj client.Object, opts ...client.SubResourceUpdateOption) error {
				return boom
			},
		}).Build()
	q := &OpQueue{Conversations: newTestStore(c), Registry: NewRegistry(), Transport: testBus()}

	op := &Op{ID: domain.RunReplyOpID("conv-1", "c1", "run-1"), Conversation: "conv-1", Channel: "c1"}
	if err := q.markUndelivered(context.Background(), op); err == nil || !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the patch error returned, not retried", err)
	}

	// Complete must not panic when the mark itself fails -- the bus task is
	// Failed regardless, from Complete's own res.Error branch.
	ch := testChannel("c1", "slack")
	q.EnqueueRunReply(context.Background(), ThreadTarget{Channel: ch, ThreadID: nil}, crRec(testConv("conv-1")), "run-1", domain.AnswerMessage("a", "s"))
	q.Claim("slack")
	q.Complete(context.Background(), op.ID, domain.OpResult{Error: "sendMessage: Too Many Requests"})
}

// Every retry conflicting is the abandoned-after-5-attempts case: markUndelivered
// gives up and names both the run and the channel.
func TestMarkUndeliveredGivesUpAfterRepeatedConflicts(t *testing.T) {
	conv := testConv("conv-1")
	conv.Namespace = testNS
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "c1", ThreadID: "t1"}}
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(conv).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, cli client.Client, subResourceName string,
				obj client.Object, opts ...client.SubResourceUpdateOption) error {
				return apierrors.NewConflict(schema.GroupResource{Resource: "conversations"}, "conv-1", errors.New("stale"))
			},
		}).Build()
	q := &OpQueue{Conversations: newTestStore(c), Registry: NewRegistry()}

	op := &Op{ID: domain.RunReplyOpID("conv-1", "c1", "run-1"), Conversation: "conv-1", Channel: "c1"}
	err := q.markUndelivered(context.Background(), op)
	if err == nil || !strings.Contains(err.Error(), "conflict") || !strings.Contains(err.Error(), "run-1") {
		t.Fatalf("err = %v, want a conflict error naming the run", err)
	}
}

func TestEnsureTopicDedupsByConversation(t *testing.T) {
	q := &OpQueue{Registry: NewRegistry(), Transport: testBus()}
	ctx := context.Background()
	ch := testChannel("c1", "slack")
	q.EnqueueEnsureTopic(ctx, ch, crRec(testConv("conv-1")), domain.TopicDescriptor{})
	q.EnqueueEnsureTopic(ctx, ch, crRec(testConv("conv-1")), domain.TopicDescriptor{}) // reconcile-driven repeat
	if op := q.Claim("slack"); op == nil || op.ID != "topic:conv-1:uid-conv-1:c1" || op.Kind != domain.OpEnsureTopic {
		t.Fatalf("first claim: %+v", op)
	}
	if op := q.Claim("slack"); op != nil {
		t.Fatalf("duplicate ensure-topic not deduped: %+v", op)
	}
	// still deduped while claimed
	q.EnqueueEnsureTopic(ctx, ch, crRec(testConv("conv-1")), domain.TopicDescriptor{})
	if op := q.Claim("slack"); op != nil {
		t.Fatalf("re-enqueue while claimed must dedup: %+v", op)
	}
}

// AllocateName reuses a name once its holder is deleted (namewords.go), so a
// brand-new Conversation object can share an exact name with one whose
// ensure-topic already completed in this same manager process. Measured
// live: the smoke suite's "chat-echo-console" recreated across two
// sequential tests never got a thread id, because a name-derived-only id
// collided with the first conversation's entry in the completed-ops dedup
// window, silently dropping the second's own enqueue forever.
//
// The fix is structural — the id embeds conv.ID (the object's own UID), so
// a reused NAME under a different UID is never the same CommandID to begin
// with — this test pins that by marking the first id settled directly
// (the local mirror is whitebox-writable, same package, mirroring the old
// test's own direct `q.recent[...] = true`) and showing the second
// conversation's own, structurally distinct id is unaffected either way.
func TestEnsureTopicDoesNotDedupAcrossDifferentConversationsSharingAName(t *testing.T) {
	q := &OpQueue{Registry: NewRegistry(), Transport: testBus()}
	ctx := context.Background()
	ch := testChannel("c1", "slack")

	first := testConv("chat-echo-console")
	q.EnqueueEnsureTopic(ctx, ch, crRec(first), domain.TopicDescriptor{})
	op := q.Claim("slack")
	if op == nil {
		t.Fatal("first conversation's ensure-topic never queued")
	}
	// Settle the UNDERLYING bus task, not just the local mirror: the first
	// and second conversation share the SAME Key (conversation NAME,
	// in the channel's one queue — outKey does not know about conv.ID), so a task left
	// Running here would block the second one's claim regardless of its
	// own, structurally distinct CommandID (design D-2's per-key
	// serialization, same queue).
	settleClaimed(t, q, op.ID)

	// A second, distinct object (different UID) reuses the exact same name.
	second := testConv("chat-echo-console")
	second.UID = types.UID("uid-chat-echo-console-reborn")
	q.EnqueueEnsureTopic(ctx, ch, crRec(second), domain.TopicDescriptor{})
	if op := q.Claim("slack"); op == nil {
		t.Fatal("a conversation reusing a deleted one's name must still get its own ensure-topic queued")
	}
}

// Both "one" and "two" are general-surface notices (crRec(nil)) on the SAME
// channel, so they share one Key — design D-2's per-key serialization means
// "two" is not claimable until "one" settles, unlike the old in-memory
// queue's single FIFO list with no such rule. Completing between claims is
// what proves FIFO order now, not a pair of claims held open at once.
func TestClaimIsFIFOAndTypeScoped(t *testing.T) {
	q := &OpQueue{Registry: NewRegistry(), Transport: testBus()}
	ctx := context.Background()
	slack := testChannel("s", "slack")
	teams := testChannel("m", "teams")
	q.EnqueueMessage(ctx, slack, crRec(nil), nil, domain.Notice("one"))
	q.EnqueueMessage(ctx, slack, crRec(nil), nil, domain.Notice("two"))
	q.EnqueueMessage(ctx, teams, crRec(nil), nil, domain.Notice("other"))

	first := q.Claim("slack")
	if first == nil || first.Message.Body != "one" {
		t.Fatalf("fifo: %+v", first)
	}
	if op := q.Claim("slack"); op != nil {
		t.Fatalf("a second op sharing the first's Key must not be claimable before it settles: %+v", op)
	}
	q.Complete(ctx, first.ID, domain.OpResult{})

	second := q.Claim("slack")
	if second == nil || second.Message.Body != "two" {
		t.Fatalf("fifo second: %+v", second)
	}
	q.Complete(ctx, second.ID, domain.OpResult{})

	if op := q.Claim("slack"); op != nil {
		t.Fatalf("teams op leaked into slack: %+v", op)
	}
	if op := q.Claim("teams"); op == nil || op.Message.Body != "other" {
		t.Fatalf("teams claim: %+v", op)
	}
}

// Claim must return promptly when nothing is claimable — handleChannelOps
// (server.go) already owns the long-poll wait, calling Claim once a
// second; a Claim that itself blocked for any real duration would stack on
// top of that wait instead of standing in for it (design D-2 moved the
// lease-lapse scan the old in-memory queue hand-rolled into the bus
// itself, which is what makes a short, bounded Claim correct now).
func TestClaimIsNonBlockingOnAnEmptyQueue(t *testing.T) {
	q := &OpQueue{Registry: NewRegistry(), Transport: testBus()}
	start := time.Now()
	if op := q.Claim("slack"); op != nil {
		t.Fatalf("empty queue claimed something: %+v", op)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("Claim on an empty queue took %v, want well under a second", elapsed)
	}
}

// A hand-over queue never redelivers (design D-17): an acknowledged message
// whose delivery TTL passes with no report is failed by the bus, and nothing
// claims it again. The clock stands in for the TTL.
func TestAcknowledgedOpWithNoReportIsFailedNeverReclaimed(t *testing.T) {
	backing := commandbusmemory.New()
	q := &OpQueue{Registry: NewRegistry(), Transport: backing.Transport()}
	ctx := context.Background()
	q.EnqueueCloseTopic(ctx, testChannel("s", "slack"), "9876", crRec(testConv("conv-1")))
	op := q.Claim("slack")
	if op == nil {
		t.Fatal("claim")
	}
	if again := q.Claim("slack"); again != nil {
		t.Fatalf("acknowledged op must not be offered: %+v", again)
	}
	backing.Advance(6 * time.Minute) // past a topic operation's 5 minutes
	if again := q.Claim("slack"); again != nil {
		t.Fatalf("a lapsed delivery TTL must not redeliver: %+v", again)
	}
	dead, err := q.Transport.DeadLetters(ctx, "out.s")
	if err != nil || len(dead) != 1 {
		t.Fatalf("the unreported op is a dead letter: %v %v", dead, err)
	}
}

func TestCompleteIsIdempotentForSends(t *testing.T) {
	q := &OpQueue{Registry: NewRegistry(), Transport: testBus()}
	ctx := context.Background()
	q.EnqueueMessage(ctx, testChannel("s", "slack"), nil, nil, domain.Notice("hello"))
	op := q.Claim("slack")
	q.Complete(ctx, op.ID, domain.OpResult{})
	if q.Pending(op.ID) {
		t.Fatal("op still pending after complete")
	}
	q.Complete(ctx, op.ID, domain.OpResult{}) // duplicate done — must not panic or resurrect
	q.Complete(ctx, "never-existed", domain.OpResult{})
	if q.Pending(op.ID) {
		t.Fatal("duplicate complete resurrected op")
	}
}

// A run reply is DERIVED, so its id must round-trip: completion maps the op
// back to the run it delivers with nothing but the id.
func TestRunReplyOpIDRoundTrips(t *testing.T) {
	id := domain.RunReplyOpID("conv-1", "chan-a", "run-7")
	got, ok := domain.ParseRunReplyOpID(id)
	if !ok || got.Conversation != "conv-1" || got.Channel != "chan-a" || got.RunID != "run-7" {
		t.Fatalf("round trip: %q -> %+v ok=%v", id, got, ok)
	}
	// A run id containing ':' keeps its tail — object names cannot, so the
	// REMAINDER is the run rather than the third field.
	if tail, _ := domain.ParseRunReplyOpID(domain.RunReplyOpID("c", "ch", "a:b")); tail.RunID != "a:b" {
		t.Fatalf("run id with a colon lost its tail: %q", tail.RunID)
	}
	// Ephemeral sends share the prefix and must NOT be mistaken for replies —
	// marking one delivered would attribute an ack to a run.
	for _, other := range []string{"send:1a", "topic:conv-1:chan-a", "input:conv-1:in-1:chan-a", ""} {
		if _, ok := domain.ParseRunReplyOpID(other); ok {
			t.Fatalf("%q must not parse as a run reply", other)
		}
	}
}

// Unlike an ack, a reply is re-derived on every reconcile: it must dedup while
// pending and after completion, or a conversation reposts its answer forever.
func TestRunReplyDedupsWhilePendingAndAfterCompletion(t *testing.T) {
	q := &OpQueue{Registry: NewRegistry(), Transport: testBus()}
	ctx := context.Background()
	ch := testChannel("c1", "slack")
	tid := "t1"
	msg := domain.AnswerMessage("done", "succeeded")

	q.EnqueueRunReply(ctx, ThreadTarget{Channel: ch, ThreadID: &tid}, crRec(testConv("conv-1")), "run-1", msg)
	q.EnqueueRunReply(ctx, ThreadTarget{Channel: ch, ThreadID: &tid}, crRec(testConv("conv-1")), "run-1", msg) // reconcile-driven repeat
	op := q.Claim("slack")
	if op == nil || op.ID != "send:conv-1:c1:run-1" {
		t.Fatalf("first claim: %+v", op)
	}
	if dup := q.Claim("slack"); dup != nil {
		t.Fatalf("duplicate reply not deduped: %+v", dup)
	}
	q.EnqueueRunReply(ctx, ThreadTarget{Channel: ch, ThreadID: &tid}, crRec(testConv("conv-1")), "run-1", msg) // re-enqueue while claimed
	if dup := q.Claim("slack"); dup != nil {
		t.Fatalf("re-enqueue while claimed must dedup: %+v", dup)
	}
	// An ack for the same conversation is EPHEMERAL and must still get through.
	q.EnqueueMessage(ctx, ch, crRec(nil), &tid, domain.Notice("working on it"))
	if ack := q.Claim("slack"); ack == nil || ack.Message.Body != "working on it" {
		t.Fatalf("an ack must never be suppressed by reply dedup: %+v", ack)
	}
}

func TestCloseTopicOpIsEnqueuedPerChannelAndSettlesOnce(t *testing.T) {
	q := &OpQueue{Registry: NewRegistry(), Transport: testBus()}
	ctx := context.Background()
	slack := testChannel("c1", "slack")
	teams := testChannel("c2", "teams")

	q.EnqueueCloseTopic(ctx, slack, "9876", crRec(testConv("conv-1")))
	q.EnqueueCloseTopic(ctx, teams, "T-42", crRec(testConv("conv-1")))
	// the finalizer re-derives the op on every pass until it lets go
	q.EnqueueCloseTopic(ctx, slack, "9876", crRec(testConv("conv-1")))

	op := q.Claim("slack")
	if op == nil || op.ID != domain.CloseTopicOpID("conv-1", "uid-conv-1", "c1") || op.Kind != domain.OpCloseTopic {
		t.Fatalf("close-topic claim: %+v", op)
	}
	if op.ThreadID == nil || *op.ThreadID != "9876" || op.Conversation != "conv-1" {
		t.Fatalf("close-topic payload: %+v", op)
	}
	if dup := q.Claim("slack"); dup != nil {
		t.Fatalf("re-enqueue while pending must dedup: %+v", dup)
	}
	// delivery is by adapter name: the sibling channel's op is its own
	if other := q.Claim("teams"); other == nil || other.ID != domain.CloseTopicOpID("conv-1", "uid-conv-1", "c2") {
		t.Fatalf("sibling channel op: %+v", other)
	}

	// empty completion body == archived
	q.Complete(ctx, op.ID, domain.OpResult{})
	if q.Pending(op.ID) {
		t.Fatal("close-topic still pending after completion")
	}
	if !q.Settled(op.ID) {
		t.Fatal("completed close-topic must report settled — the finalizer reads this")
	}
	// and it is NOT regenerated: a completed close-topic stays completed
	// (within the dedup window)
	q.EnqueueCloseTopic(ctx, slack, "9876", crRec(testConv("conv-1")))
	if again := q.Claim("slack"); again != nil {
		t.Fatalf("completed close-topic was regenerated: %+v", again)
	}
}

// A failed close-topic is FINAL (design D-17): the adapter retried against its
// surface until the delivery TTL, so the bus does not retry it. The reconciler
// re-derives what is still owed once the stable id's park cool-off has passed.
func TestFailedCloseTopicIsFinalAndReDerivableAfterTheCoolOff(t *testing.T) {
	backing := commandbusmemory.New()
	q := &OpQueue{Registry: NewRegistry(), Transport: backing.Transport()}
	ctx := context.Background()
	ch := testChannel("c1", "slack")
	q.EnqueueCloseTopic(ctx, ch, "9876", crRec(testConv("conv-1")))
	op := q.Claim("slack")
	q.Complete(ctx, op.ID, domain.OpResult{Error: "closeForumTopic: chat not found"})
	if q.Pending(op.ID) || q.Settled(op.ID) {
		t.Fatal("a failed close-topic is final: neither pending nor settled")
	}
	backing.Advance(6 * time.Minute)                                // past the park cool-off
	q.EnqueueCloseTopic(ctx, ch, "9876", crRec(testConv("conv-1"))) // the reconciler's own re-derive
	again := q.Claim("slack")
	if again == nil {
		t.Fatal("a failed close-topic must be re-derivable once the cool-off passes: the thread is still owed an archive")
	}
	if again.ID != domain.CloseTopicOpID("conv-1", "uid-conv-1", "c1") {
		t.Fatalf("re-derived op must keep the stable id: %+v", again)
	}
}

// A conversation named "conv-1" that already settled its close-topic and
// delete-conversation ops must not suppress the SAME ops for a later,
// different conversation that reuses the name after the first is deleted
// (conversation-identity Decision 1/7) — the exact dedup-window hazard
// EnsureTopic's own id was already fixed for (see its doc comment, and the
// live incident it names). Without conv.ID in the id, the second
// conversation's own farewell/deletion notice would be silently dropped.
func TestCloseTopicAndDeleteConversationOpIDsDoNotCollideAcrossTwoLivesOfOneName(t *testing.T) {
	q := &OpQueue{Registry: NewRegistry(), Transport: testBus()}
	ctx := context.Background()
	ch := testChannel("c1", "slack")

	firstLife := crRec(testConv("conv-1")) // ID "uid-conv-1"
	secondLife := &state.ConversationRecord{Name: "conv-1", ID: "uid-conv-1-reborn"}

	q.EnqueueCloseTopic(ctx, ch, "T-1", firstLife)
	first := q.Claim("slack")
	q.Complete(ctx, first.ID, domain.OpResult{})
	if !q.Settled(first.ID) {
		t.Fatal("first life's close-topic must settle")
	}

	q.EnqueueCloseTopic(ctx, ch, "T-2", secondLife)
	second := q.Claim("slack")
	if second == nil {
		t.Fatal("second life's close-topic was suppressed by the first life's settled id — the name was reused, the conversation was not")
	}
	if second.ID == first.ID {
		t.Fatalf("two lives of one name must not share a close-topic id: %q", second.ID)
	}
	// Settle it: the per-key convoy lane (one message in flight per
	// conversation name, design D-17/the command bus's convoy queue) would
	// otherwise block the delete-conversation op below, which is a separate
	// concern from the id-collision this test is proving.
	q.Complete(ctx, second.ID, domain.OpResult{})

	q.EnqueueDeleteConversation(ctx, ch, "T-1", firstLife)
	firstGone := q.Claim("slack")
	q.Complete(ctx, firstGone.ID, domain.OpResult{})
	if !q.Settled(firstGone.ID) {
		t.Fatal("first life's delete-conversation must settle")
	}

	q.EnqueueDeleteConversation(ctx, ch, "T-2", secondLife)
	secondGone := q.Claim("slack")
	if secondGone == nil {
		t.Fatal("second life's delete-conversation was suppressed by the first life's settled id")
	}
	if secondGone.ID == firstGone.ID {
		t.Fatalf("two lives of one name must not share a delete-conversation id: %q", secondGone.ID)
	}
}

type fakeProvider struct {
	mu    sync.Mutex
	sends []string
}

func (f *fakeProvider) EnsureTopic(ctx context.Context, topic domain.TopicDescriptor) (string, error) {
	return "T-1", nil
}

// An in-process provider RENDERS like any adapter — it receives the semantic
// message, not text — so this fake records what it would have composed.
func (f *fakeProvider) Send(ctx context.Context, threadID *string, msg domain.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, msg.Body)
	return nil
}

// In-process delivery is now a real consumer.Pool, started by Run (design
// D-10's "in-process providers become a consumer consuming out.<channel>"),
// never a one-shot goroutine fired from inside enqueue — so this test
// drives Run itself, in the background, for the fake registered type.
func TestInProcessProviderServesRegisteredType(t *testing.T) {
	reg := NewRegistry()
	fake := &fakeProvider{}
	reg.Register("web", func(ctx context.Context, channelName string) (Provider, error) { return fake, nil })
	q := &OpQueue{Registry: reg, Transport: testBus()}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); _ = q.Run(ctx) }()

	q.EnqueueMessage(context.Background(), testChannel("w", "web"), nil, nil, domain.Notice("hi there"))

	deadline := time.Now().Add(3 * time.Second)
	for {
		fake.mu.Lock()
		n := len(fake.sends)
		fake.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("in-process provider never received the send")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if op := q.Claim("web"); op != nil {
		t.Fatalf("in-process op leaked to the external adapter queue: %+v", op)
	}
	cancel()
	<-done
}

// A close that is RETRIED must say goodbye once, not once per attempt.
//
// Found by a live smoke: the CRD in that cluster did not yet allow phase
// `Closed`, so every close attempt posted its farewell and then failed its
// status write, and the reconciler retried for seven hours. Four farewells
// landed in one thread. The farewell still goes first — a thread that stops
// with no word is indistinguishable from a fault — so the fix is a stable id.
func TestFarewellIsPostedOncePerClose(t *testing.T) {
	q := &OpQueue{Registry: NewRegistry(), Transport: testBus()}
	ctx := context.Background()
	ch := testChannel("c1", "slack")
	conv := testConv("conv-1")
	tid := "9876"

	for i := 0; i < 3; i++ {
		q.EnqueueFarewell(ctx, ch, crRec(conv), &tid, domain.Notice("goodbye"))
	}
	ops := drainOps(q, "slack")
	if len(ops) != 1 {
		t.Fatalf("a retried close must post ONE farewell, got %d", len(ops))
	}
	// Complete it: design D-2 blocks the NEXT op sharing this conversation×
	// channel Key (the reopen's own farewell, below) until this one settles.
	for _, op := range ops {
		q.Complete(ctx, op.ID, domain.OpResult{})
	}

	// ...but a conversation closed, REOPENED and closed again is owed a second.
	conv.Status.Reopens = 1
	q.EnqueueFarewell(ctx, ch, crRec(conv), &tid, domain.Notice("goodbye again"))
	if ops := drainOps(q, "slack"); len(ops) != 1 {
		t.Fatalf("a close after a reopen must post its own farewell, got %d", len(ops))
	}
}

// settleClaimed Settles id's underlying bus task directly, bypassing
// Complete's own side-effect handlers — for a test that only needs the Key
// this op occupies released (design D-2's per-key serialization: an
// unsettled task blocks every later one sharing its Key, regardless of
// Kind), not the full Complete behaviour (which needs a wired
// Conversations store for ensure-topic/close-topic/run-reply kinds).
func settleClaimed(t *testing.T, q *OpQueue, id string) {
	t.Helper()
	q.mu.Lock()
	entry, ok := q.claimed[id]
	if ok {
		delete(q.claimed, id)
	}
	q.mu.Unlock()
	if !ok {
		t.Fatalf("settleClaimed: %q is not currently claimed", id)
	}
	if err := q.Transport.Settle(context.Background(), entry.uid, entry.token); err != nil {
		t.Fatalf("settleClaimed: %v", err)
	}
	q.markFromState(id, command.StateSucceeded)
}

func drainOps(q *OpQueue, adapter string) []*Op {
	var out []*Op
	for {
		op := q.Claim(adapter)
		if op == nil {
			return out
		}
		out = append(out, op)
	}
}

// THE 2026-08-13 REGRESSION, IN ITS NEW SHAPE. The old queue had no retry of
// its own, so a rejected send released its stable id by hand so the NEXT
// reconcile pass could re-derive it; this rewrite replaces that release with
// the bus's own attempts+backoff (design D-5, out.stable: 8 attempts, 5s→5m
// jittered) — a failed send is RETRIED, not silently dropped, and the
// answer in status.runs[].result is never stranded either way. Advancing
// the clock is what stands in for "the backoff elapsed", the same way it
// does for close-topic above.
func TestFailedSendIsFinalAndReDerivableAfterTheCoolOff(t *testing.T) {
	backing := commandbusmemory.New()
	q := &OpQueue{Registry: NewRegistry(), Transport: backing.Transport()}
	ctx := context.Background()
	ch := testChannel("c1", "slack")
	tid := "t1"
	msg := domain.AnswerMessage("the answer", "succeeded")

	q.EnqueueRunReply(ctx, ThreadTarget{Channel: ch, ThreadID: &tid}, crRec(testConv("conv-1")), "run-1", msg)
	op := q.Claim("slack")
	if op == nil {
		t.Fatal("no reply queued")
	}
	q.Complete(ctx, op.ID, domain.OpResult{Error: "sendMessage: Too Many Requests: retry after 30"})
	if q.Pending(op.ID) || q.Settled(op.ID) {
		t.Fatal("a failed send is final (design D-17): neither pending nor settled")
	}

	backing.Advance(6 * time.Minute)                                                                           // past the park cool-off
	q.EnqueueRunReply(ctx, ThreadTarget{Channel: ch, ThreadID: &tid}, crRec(testConv("conv-1")), "run-1", msg) // the reconciler backstop
	again := q.Claim("slack")
	if again == nil {
		t.Fatal("a failed send must be re-derivable once its backoff elapses: the answer is still owed to the thread")
	}
	if again.ID != op.ID {
		t.Fatalf("re-derived reply must keep the stable id: %s != %s", again.ID, op.ID)
	}

	// ...and a SUCCESSFUL one still dedups, or the backstop would repost every
	// answer on every reconcile.
	q.Complete(ctx, again.ID, domain.OpResult{})
	q.EnqueueRunReply(ctx, ThreadTarget{Channel: ch, ThreadID: &tid}, crRec(testConv("conv-1")), "run-1", msg)
	if dup := q.Claim("slack"); dup != nil {
		t.Fatalf("a delivered reply must stay deduped: %+v", dup)
	}
}

// The same rule on the card path, pinned independently: a card and a reply are
// both stable sends, but they are derived by different passes, and one covering
// the other is exactly the assumption that let this bug hide.
func TestFailedInputCardIsReDerivable(t *testing.T) {
	backing := commandbusmemory.New()
	q := &OpQueue{Registry: NewRegistry(), Transport: backing.Transport()}
	ctx := context.Background()
	ch := testChannel("c1", "slack")
	tid := "t1"
	card := domain.SignalMessage(domain.SignalCard{Pipeline: "k8s-ops", Source: "cluster-events", Title: "PodCrashLooping", InputRef: "i1", Body: "the alert body", OriginKind: string(agentopsv1alpha1.OriginSignal)})

	q.EnqueueInputDelivery(ctx, ThreadTarget{Channel: ch, ThreadID: &tid}, crRec(testConv("conv-1")), "i1", card)
	op := q.Claim("slack")
	if op == nil {
		t.Fatal("no card queued")
	}
	q.Complete(ctx, op.ID, domain.OpResult{Error: "sendMessage: Too Many Requests: retry after 30"})

	backing.Advance(6 * time.Minute)
	q.EnqueueInputDelivery(ctx, ThreadTarget{Channel: ch, ThreadID: &tid}, crRec(testConv("conv-1")), "i1", card)
	again := q.Claim("slack")
	if again == nil {
		t.Fatal("a failed input card must be re-derivable: the thread never opened with its event")
	}
	if again.ID != op.ID {
		t.Fatalf("re-derived card must keep the stable id: %s != %s", again.ID, op.ID)
	}
}

// delete-conversation is declared NEVER PARKED (design D-5) — a deliberate
// reversal of the old queue's own "stays suppressed forever after one
// failure" behaviour (there was no object left to re-derive from, so a
// permanent release-once-and-done was the only safety net available). The
// bus retries it 3 times with a fixed 5s backoff; once genuinely Dead, the
// zero park cool-off means the VERY NEXT re-derive is immediately
// resubmittable — the finalizer's own grace period, not this op's dedup
// state, is what eventually gives up (OpDeleteConversation's own doc
// comment).
func TestFailedDeleteConversationRetriesThenResubmitsImmediatelyOnceDead(t *testing.T) {
	backing := commandbusmemory.New()
	q := &OpQueue{Registry: NewRegistry(), Transport: backing.Transport()}
	ctx := context.Background()
	ch := testChannel("c1", "slack")

	q.EnqueueDeleteConversation(ctx, ch, "9876", crRec(testConv("conv-1")))
	for i := 0; i < 3; i++ {
		op := q.Claim("slack")
		if op == nil {
			t.Fatalf("attempt %d: no delete-conversation queued", i+1)
		}
		q.Complete(ctx, op.ID, domain.OpResult{Error: "sendMessage: chat not found"})
		backing.Advance(6 * time.Second) // past the fixed 5s backoff
		q.EnqueueDeleteConversation(ctx, ch, "9876", crRec(testConv("conv-1")))
	}
	// Three attempts exhausted: the task is now Dead. Never parked, so the
	// re-derive inside the loop's own last iteration already produced a
	// fresh, immediately-claimable task.
	if q.Claim("slack") == nil {
		t.Fatal("a dead delete-conversation (never parked) must be immediately resubmittable")
	}
}

// Every op leaving the queue for a known conversation carries, beside its
// display name in Conversation, both its system identity in ConversationID
// (conv.ID) and its correlation key in CorrelationID (conv.CorrelationID) —
// channel-adapter-contract OPS-9/"Every outbound operation carries the
// conversation's identity" — additive, so a conformant adapter that does not
// recognise either field keeps working. Exercises the three distinct call
// shapes: a method that already took the whole Conversation (EnsureTopic),
// one changed from a bare name to the Conversation (CloseTopic), and
// EnqueueMessage's own nilable conv, which must stay empty with no
// conversation to source it from.
func TestOpsCarryTheOwningIdentityAndCorrelationID(t *testing.T) {
	ctx := context.Background()
	q := &OpQueue{Registry: NewRegistry(), Transport: testBus()}
	ch := testChannel("c1", "slack")

	withID := testConv("conv-with-id")
	withID.Spec.CorrelationID = "corr-77"
	wantID := string(withID.UID)

	// Every one of the next three ops shares conv-with-id × c1 as its Key
	// (design D-2: Key is conversation × channel, the SAME for every op
	// kind on that pair) — each must settle before the next is claimable.
	q.EnqueueEnsureTopic(ctx, ch, crRec(withID), domain.TopicDescriptor{Source: "vm-alerts", Kind: "alert"})
	op := q.Claim("slack")
	if op == nil || op.ConversationID != wantID || op.CorrelationID != "corr-77" {
		t.Fatalf("ensure-topic must carry both the identity and the correlationId: %+v", op)
	}
	settleClaimed(t, q, op.ID)

	tid := "t-1"
	q.EnqueueCloseTopic(ctx, ch, tid, crRec(withID))
	op = q.Claim("slack")
	if op == nil || op.ConversationID != wantID || op.CorrelationID != "corr-77" || op.Conversation != "conv-with-id" {
		t.Fatalf("close-topic must carry the name, the identity and the correlationId: %+v", op)
	}
	settleClaimed(t, q, op.ID)

	q.EnqueueMessage(ctx, ch, crRec(withID), &tid, domain.Notice("hello"))
	if op := q.Claim("slack"); op == nil || op.ConversationID != wantID || op.CorrelationID != "corr-77" {
		t.Fatalf("a message bound to a conversation must carry its identity and correlationId: %+v", op)
	}

	// no correlationId to adopt — legacy conversation, never backfilled. The
	// identity is still carried: ID is always backend-minted.
	legacy := testConv("conv-legacy")
	q.EnqueueEnsureTopic(ctx, ch, crRec(legacy), domain.TopicDescriptor{Source: "vm-alerts", Kind: "alert"})
	if op := q.Claim("slack"); op == nil || op.ConversationID != string(legacy.UID) || op.CorrelationID != "" {
		t.Fatalf("a legacy conversation's op must carry its identity but no correlationId: %+v", op)
	}

	// no conversation at all — a general-surface notice
	q.EnqueueMessage(ctx, ch, crRec(nil), nil, domain.Notice("unwired source dropped a signal"))
	if op := q.Claim("slack"); op == nil || op.ConversationID != "" || op.CorrelationID != "" || op.Conversation != "" {
		t.Fatalf("a conversation-less notice must carry neither name, identity nor correlationId: %+v", op)
	}
}

// Complete decides Settle vs Fail from TWO independent facts (design D-10):
// the adapter's own res.Error, AND whatever the synchronous side-effect
// handler itself reports. Here the adapter's call SUCCEEDS (res.Error == ""
// and a thread id comes back) but the manager's own Kubernetes write fails —
// the task must still be Failed (so the bus retries it), never silently
// Settled, or the thread binding this op exists to create is lost for good.
func TestCompleteFailsTheTaskWhenTheHandlerWriteFailsDespiteAdapterSuccess(t *testing.T) {
	conv := testConv("conv-1")
	conv.Namespace = testNS
	boom := errors.New("boom")
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(conv).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, cli client.Client, subResourceName string,
				obj client.Object, opts ...client.SubResourceUpdateOption) error {
				return boom
			},
		}).Build()
	q := &OpQueue{Conversations: newTestStore(c), Registry: NewRegistry(), Transport: testBus()}
	ctx := context.Background()
	ch := testChannel("c1", "slack")

	q.EnqueueEnsureTopic(ctx, ch, crRec(conv), domain.TopicDescriptor{})
	op := q.Claim("slack")
	if op == nil {
		t.Fatal("no ensure-topic queued")
	}
	q.Complete(ctx, op.ID, domain.OpResult{ThreadID: "t1"}) // the adapter succeeded

	if q.Pending(op.ID) {
		t.Fatal("a handler-write failure must Fail the task (final), not leave it pending")
	}
	if q.Settled(op.ID) {
		t.Fatal("a handler-write failure must not report settled")
	}
}

// Stats() aggregates over the three out.<channel> kinds and reports WHICH op
// and WHICH conversation is oldest in each of the queued/claimed buckets —
// the identities command.QueueStats gained for exactly this (task 6's
// own extension to lib/cqrs-command-nats/stats.go).
func TestStatsReportsPerAdapterIdentities(t *testing.T) {
	q := &OpQueue{Registry: NewRegistry(), Transport: testBus()}
	ctx := context.Background()
	ch := testChannel("c1", "slack")

	// Different conversations -> different Keys, so both can be queued/
	// claimed independently rather than serializing behind one another.
	// conv-claimed's op is submitted FIRST, so the one Claim call below
	// (oldest-first ordering, design D-2) deterministically takes it,
	// leaving conv-queued's op the only one still sitting in the queue.
	q.EnqueueMessage(ctx, ch, crRec(testConv("conv-claimed")), nil, domain.Notice("claimed"))
	q.EnqueueMessage(ctx, ch, crRec(testConv("conv-queued")), nil, domain.Notice("queued"))

	claimed := q.Claim("slack")
	if claimed == nil || claimed.Conversation != "conv-claimed" {
		t.Fatalf("expected to claim conv-claimed's op (submitted first): %+v", claimed)
	}

	stats := q.Stats()
	var st *QueueStat
	for i := range stats {
		if stats[i].Adapter == "slack" {
			st = &stats[i]
		}
	}
	if st == nil {
		t.Fatalf("no stats for slack: %+v", stats)
	}
	if st.Queued != 1 || st.Claimed != 1 {
		t.Fatalf("Queued/Claimed = %d/%d, want 1/1: %+v", st.Queued, st.Claimed, st)
	}
	if st.OldestQueuedConv != "conv-queued" {
		t.Fatalf("OldestQueuedConv = %q, want conv-queued: %+v", st.OldestQueuedConv, st)
	}
	if st.OldestClaimedConv != "conv-claimed" || st.OldestClaimedOpID != claimed.ID {
		t.Fatalf("OldestClaimedConv/OpID = %q/%q, want conv-claimed/%q: %+v",
			st.OldestClaimedConv, st.OldestClaimedOpID, claimed.ID, st)
	}
}

// An adapter with nothing outstanding is simply absent from Stats() — the
// old in-memory map read the same way, and a reader of /api/queues should
// not have to tell "quiet" from "unheard of" apart.
func TestStatsOmitsAnAdapterWithNothingOutstanding(t *testing.T) {
	q := &OpQueue{Registry: NewRegistry(), Transport: testBus()}
	ctx := context.Background()
	q.EnqueueMessage(ctx, testChannel("s", "slack"), nil, nil, domain.Notice("hi"))
	op := q.Claim("slack")
	q.Complete(ctx, op.ID, domain.OpResult{})

	for _, st := range q.Stats() {
		if st.Adapter == "slack" {
			t.Fatalf("a settled adapter with nothing outstanding must be absent: %+v", st)
		}
	}
}
