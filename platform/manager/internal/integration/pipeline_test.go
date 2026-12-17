// Pipeline + multi-channel conversation tests: wiring validation, source
// SHARING, per-channel topic ensure, the at-least-one dispatch gate, forced
// result delivery, reply/ack fan-out, and attributed cross-channel relay.
package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/controller"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/httpapi"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
)

func mkPipeline(t *testing.T, name string, sources, channels []string, profile string) {
	t.Helper()
	p := &agentopsv1alpha1.Pipeline{}
	p.Name, p.Namespace = name, ns
	for _, s := range sources {
		p.Spec.SignalSourceRefs = append(p.Spec.SignalSourceRefs, agentopsv1alpha1.ObjectRef{Name: s})
	}
	for _, c := range channels {
		p.Spec.ChannelRefs = append(p.Spec.ChannelRefs, agentopsv1alpha1.ObjectRef{Name: c})
	}
	p.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: profile}
	if err := k8sClient.Create(context.Background(), p); err != nil {
		t.Fatal(err)
	}
}

func reconcilePipeline(t *testing.T, name string) *agentopsv1alpha1.Pipeline {
	t.Helper()
	rc := &controller.PipelineReconciler{Client: k8sClient}
	if _, err := rc.Reconcile(context.Background(),
		ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: name}}); err != nil {
		t.Fatal(err)
	}
	var p agentopsv1alpha1.Pipeline
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, &p); err != nil {
		t.Fatal(err)
	}
	return &p
}

func reconcileSignalSource(t *testing.T, name string) *agentopsv1alpha1.SignalSource {
	t.Helper()
	rc := &controller.SignalSourceReconciler{Client: k8sClient, Signals: stores.Signals, Cooldowns: stores.Cooldowns}
	if _, err := rc.Reconcile(context.Background(),
		ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: name}}); err != nil {
		t.Fatal(err)
	}
	var src agentopsv1alpha1.SignalSource
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, &src); err != nil {
		t.Fatal(err)
	}
	return &src
}

// cleanupConversation force-removes a conversation and its runtime pod so the
// active-conversation cap stays predictable for later tests. The close-topics
// finalizer is stripped rather than driven: without a reconciler running here
// the object would sit Terminating forever and the name would stay taken.
func cleanupConversation(t *testing.T, name string) {
	t.Helper()
	ctx := context.Background()
	pod := &corev1.Pod{}
	pod.Name, pod.Namespace = runtimepod.PodName(name), ns
	_ = k8sClient.Delete(ctx, pod, client.GracePeriodSeconds(0))
	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = name, ns
	_ = k8sClient.Delete(ctx, conv)
	dropCloseFinalizer(t, name)
}

// dropCloseFinalizer releases a deleting conversation in tests that never run
// the finalize path themselves.
func dropCloseFinalizer(t *testing.T, name string) {
	t.Helper()
	ctx := context.Background()
	var conv agentopsv1alpha1.Conversation
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &conv); err != nil {
		return
	}
	if len(conv.Finalizers) == 0 {
		return
	}
	patch := client.MergeFrom(conv.DeepCopy())
	conv.Finalizers = nil
	_ = k8sClient.Patch(ctx, &conv, patch)
}

func TestPipelineValidationAndSharing(t *testing.T) {
	mkProfile(t, "prof-pipe")
	mkChannel(t, "pipe-chan-a", "pipe-ta")
	mkSignalSource(t, "pipe-src", "pipe-sig", "")

	// all refs resolve → Ready
	mkPipeline(t, "pipe-ok", []string{"pipe-src"}, []string{"pipe-chan-a"}, "prof-pipe")
	if p := reconcilePipeline(t, "pipe-ok"); !apimeta.IsStatusConditionTrue(p.Status.Conditions, "Ready") {
		t.Fatalf("Ready expected: %+v", p.Status.Conditions)
	}

	// dangling reference → Ready=False naming it
	mkPipeline(t, "pipe-dangling", []string{"no-such-source"}, []string{"pipe-chan-a"}, "prof-pipe")
	p := reconcilePipeline(t, "pipe-dangling")
	ready := apimeta.FindStatusCondition(p.Status.Conditions, "Ready")
	if ready == nil || ready.Status != "False" || !strings.Contains(ready.Message, "no-such-source") {
		t.Fatalf("dangling ref not surfaced: %+v", p.Status.Conditions)
	}

	// A SECOND pipeline on the same source is a valid configuration, not a
	// conflict: sources are shareable exactly as channels are, and a signal
	// there opens a conversation on each. Both stay Ready, and no
	// SourceConflict condition is written on either — the condition type is
	// gone, so a stale one would have to be invented to appear.
	mkPipeline(t, "pipe-second", []string{"pipe-src"}, []string{"pipe-chan-a"}, "prof-pipe")
	p = reconcilePipeline(t, "pipe-second")
	if !apimeta.IsStatusConditionTrue(p.Status.Conditions, "Ready") {
		t.Fatalf("second pipeline on a shared source must be Ready: %+v", p.Status.Conditions)
	}
	if c := apimeta.FindStatusCondition(p.Status.Conditions, "SourceConflict"); c != nil {
		t.Fatalf("no SourceConflict condition may be written: %+v", c)
	}

	// A condition a PREVIOUS manager wrote must be CLEARED, not merely left
	// unwritten: deleting the writer does not delete what it already wrote, so
	// on upgrade the stale one would sit there forever next to Ready=True.
	stale := p.DeepCopy()
	apimeta.SetStatusCondition(&stale.Status.Conditions, metav1.Condition{
		Type: "SourceConflict", Status: metav1.ConditionTrue, Reason: "SourceConflict",
		Message: "sources already claimed by older pipelines: pipe-src (by pipe-ok)",
	})
	if err := k8sClient.Status().Patch(context.Background(), stale, client.MergeFrom(p)); err != nil {
		t.Fatal(err)
	}
	p = reconcilePipeline(t, "pipe-second")
	if c := apimeta.FindStatusCondition(p.Status.Conditions, "SourceConflict"); c != nil {
		t.Fatalf("a stale SourceConflict from an older manager must be removed: %+v", c)
	}
	if p := reconcilePipeline(t, "pipe-ok"); !apimeta.IsStatusConditionTrue(p.Status.Conditions, "Ready") {
		t.Fatalf("first pipeline must stay Ready: %+v", p.Status.Conditions)
	}

	// the source names BOTH servers on Wired — the count is what tells an
	// operator how many conversations one signal will open
	src := reconcileSignalSource(t, "pipe-src")
	wired := apimeta.FindStatusCondition(src.Status.Conditions, controller.ConditionWired)
	if wired == nil || wired.Status != "True" ||
		!strings.Contains(wired.Message, "pipe-ok") || !strings.Contains(wired.Message, "pipe-second") {
		t.Fatalf("Wired must name every serving pipeline: %+v", wired)
	}

	// channels may be shared between pipelines — no conflict
	mkPipeline(t, "pipe-sharechan", nil, []string{"pipe-chan-a"}, "prof-pipe")
	if p := reconcilePipeline(t, "pipe-sharechan"); !apimeta.IsStatusConditionTrue(p.Status.Conditions, "Ready") {
		t.Fatalf("channel sharing must not conflict: %+v", p.Status.Conditions)
	}
}

// TestPipelineRuntimeRefValidation covers `spec.runtimeRef`'s Ready check and
// the deliberate asymmetry beside it: `spec.serviceAccountName` names an
// identity the manager holds no RBAC to confirm, so it stays unchecked.
func TestPipelineRuntimeRefValidation(t *testing.T) {
	mkProfile(t, "prof-rtref")
	mkRuntime(t, "rtref-runtime", "example.com/runtime:v1", "")

	// no runtimeRef → resolves to "default" elsewhere in the chain, not a miss
	mkPipeline(t, "rtref-unset", nil, nil, "prof-rtref")
	if p := reconcilePipeline(t, "rtref-unset"); !apimeta.IsStatusConditionTrue(p.Status.Conditions, "Ready") {
		t.Fatalf("unset runtimeRef must stay Ready: %+v", p.Status.Conditions)
	}

	// runtimeRef naming an AgentRuntime that exists → Ready
	mkWiredPipeline(t, "rtref-ok", nil, "prof-rtref", "rtref-runtime", "")
	if p := reconcilePipeline(t, "rtref-ok"); !apimeta.IsStatusConditionTrue(p.Status.Conditions, "Ready") {
		t.Fatalf("existing runtimeRef must stay Ready: %+v", p.Status.Conditions)
	}

	// runtimeRef naming an AgentRuntime that does not exist → Ready=False naming it
	mkWiredPipeline(t, "rtref-dangling", nil, "prof-rtref", "no-such-runtime", "")
	p := reconcilePipeline(t, "rtref-dangling")
	ready := apimeta.FindStatusCondition(p.Status.Conditions, "Ready")
	if ready == nil || ready.Status != "False" || !strings.Contains(ready.Message, "agentruntime/no-such-runtime") {
		t.Fatalf("dangling runtimeRef not surfaced: %+v", p.Status.Conditions)
	}

	// serviceAccountName naming nothing is NOT checked — the manager holds no
	// `serviceaccounts` RBAC, and a missing one already fails loudly at pod
	// admission. An untested deliberate asymmetry reads as an oversight.
	mkWiredPipeline(t, "rtref-sa-unchecked", nil, "prof-rtref", "", "no-such-serviceaccount")
	if p := reconcilePipeline(t, "rtref-sa-unchecked"); !apimeta.IsStatusConditionTrue(p.Status.Conditions, "Ready") {
		t.Fatalf("an unresolvable serviceAccountName must not affect Ready: %+v", p.Status.Conditions)
	}
}

func TestMultiChannelConversationMirroring(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-mc")
	mkChannel(t, "mc-a", "mc-ta")
	mkChannel(t, "mc-b", "mc-tb")
	mkChatSource(t, "mc-src", "mc-a")
	mkPipeline(t, "mc-pipe", []string{"mc-src"}, []string{"mc-a", "mc-b"}, "prof-mc")
	reconcilePipeline(t, "mc-pipe")

	srv := apiServer()
	// chat originating on channel A → conversation bound to BOTH channels
	rec := chatSignal(t, srv, "mc-src", "mc-a", "/mc-pipe mirror me")
	if rec.Code != 202 {
		t.Fatalf("inbound: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	conv := findConversationBoundToBoth(t, ctx, "mc-a", "mc-b")
	defer cleanupConversation(t, conv.Name)

	// gate: no bindings yet → no dispatch
	if idle := adapterReq(srv, "GET", "/work?convo="+string(conv.UID)+"&consumer=it-consumer&wait=0", nil, ""); idle.Code != 204 {
		t.Fatalf("gate before any binding: %d", idle.Code)
	}

	// reconcile enqueues one ensure-topic per channel
	rc := reconcilerWithOps(srv.Ops)
	if _, err := rc.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: conv.Name}}); err != nil {
		t.Fatal(err)
	}
	// complete only channel A first — at-least-one gate lifts
	claimTopic(t, srv, conv.Name, "mc-ta", "111")
	unit := mirroringAssertDispatchAfterFirstBinding(t, srv, conv.Name)

	// channel B's topic lands late — binding still recorded
	claimTopic(t, srv, conv.Name, "mc-tb", "222")
	mirroringAssertBothBindingsRecorded(t, ctx, conv.Name)
	mirroringAssertOpeningMessageReachesLateChannelOnly(t, ctx, rc, srv, conv.Name)

	// run completes → manager fans the result out to BOTH channels' threads
	rec = adapterReq(srv, "POST", "/work/done",
		map[string]any{"convo": string(conv.UID), "runId": unit.RunID, "status": "succeeded", "result": "the mirrored answer"}, "")
	if rec.Code != 200 {
		t.Fatalf("work done: %d %s", rec.Code, rec.Body.String())
	}
	expectSend(t, srv, "mc-ta", "111", "the mirrored answer")
	expectSend(t, srv, "mc-tb", "222", "the mirrored answer")

	mirroringAssertThreadedReplyRelaysAndAcksBoth(t, ctx, srv, conv.Name)
}

// findConversationBoundToBoth returns the conversation bound to both
// channels, failing the test when none renders.
func findConversationBoundToBoth(t *testing.T, ctx context.Context, chA, chB string) *agentopsv1alpha1.Conversation {
	t.Helper()
	var list agentopsv1alpha1.ConversationList
	_ = k8sClient.List(ctx, &list, client.InNamespace(ns))
	for i := range list.Items {
		if list.Items[i].BoundTo(chA) && list.Items[i].BoundTo(chB) {
			return &list.Items[i]
		}
	}
	t.Fatal("conversation not bound to both pipeline channels")
	return nil
}

// claimTopic answers a pending ensure-topic op for chanType with threadID.
func claimTopic(t *testing.T, srv *httpapi.Server, convName, chanType, threadID string) {
	t.Helper()
	rec := adapterReq(srv, "GET", "/channel/ops?adapter="+chanType+"&contract=3&wait=0", nil, "test-adapter-token")
	if rec.Code != 200 {
		t.Fatalf("%s ensure-topic expected: %d", chanType, rec.Code)
	}
	var op chat.Op
	_ = json.Unmarshal(rec.Body.Bytes(), &op)
	if op.Kind != chat.OpEnsureTopic || op.Conversation != convName {
		t.Fatalf("op: %+v", op)
	}
	if rec := adapterReq(srv, "POST", fmt.Sprintf("/channel/ops/%s/done", op.ID),
		chat.OpResult{ThreadID: threadID}, "test-adapter-token"); rec.Code != 200 {
		t.Fatalf("done: %d", rec.Code)
	}
}

// expectSend claims a pending send op for chanType, asserting it targets
// threadID and its body contains contains, then COMPLETES it: design D-2
// serializes every op sharing one conversation×channel Key strictly, and
// this test calls expectSend more than once against the SAME key (a
// conversation's reply, then its acks, on one channel) — leaving an
// earlier one claimed-but-unsettled would block every later one bound for
// the same thread.
func expectSend(t *testing.T, srv *httpapi.Server, chanType, threadID, contains string) chat.Op {
	t.Helper()
	rec := adapterReq(srv, "GET", "/channel/ops?adapter="+chanType+"&contract=3&wait=0", nil, "test-adapter-token")
	if rec.Code != 200 {
		t.Fatalf("%s send expected: %d", chanType, rec.Code)
	}
	var op chat.Op
	_ = json.Unmarshal(rec.Body.Bytes(), &op)
	if op.Kind != chat.OpSend || op.ThreadID == nil || *op.ThreadID != threadID || !strings.Contains(opBody(op), contains) {
		t.Fatalf("%s send op: %+v", chanType, op)
	}
	if rec := adapterReq(srv, "POST", fmt.Sprintf("/channel/ops/%s/done", op.ID), chat.OpResult{}, "test-adapter-token"); rec.Code != 200 {
		t.Fatalf("%s complete send op: %d", chanType, rec.Code)
	}
	return op
}

func mirroringAssertDispatchAfterFirstBinding(t *testing.T, srv *httpapi.Server, convName string) struct {
	RunID      string  `json:"runId"`
	ThreadID   *string `json:"threadId"`
	PromptText string  `json:"promptText"`
} {
	t.Helper()
	rec := adapterReq(srv, "GET", "/work?convo="+convoID(t, convName)+"&consumer=it-consumer&wait=0", nil, "")
	if rec.Code != 200 {
		t.Fatalf("dispatch after first binding: %d %s", rec.Code, rec.Body.String())
	}
	var unit struct {
		RunID      string  `json:"runId"`
		ThreadID   *string `json:"threadId"`
		PromptText string  `json:"promptText"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &unit)
	// multi-channel: no runtime thread id; delivery is the operator's job
	if unit.ThreadID != nil {
		t.Fatalf("multi-channel unit must carry no thread id: %v", *unit.ThreadID)
	}
	if !strings.Contains(unit.PromptText, "printed answer IS the deliverable") {
		t.Fatalf("result delivery wording missing: %.200s", unit.PromptText)
	}
	if !strings.Contains(unit.PromptText, "Do not attempt to send chat messages yourself") {
		t.Fatalf("prompt must forbid agent-side posting: %.200s", unit.PromptText)
	}
	return unit
}

func mirroringAssertBothBindingsRecorded(t *testing.T, ctx context.Context, convName string) {
	t.Helper()
	var bound agentopsv1alpha1.Conversation
	_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: convName}, &bound)
	if bound.ThreadFor("mc-a") == nil || bound.ThreadFor("mc-b") == nil {
		t.Fatalf("expected both bindings: %+v", bound.Status.Threads)
	}
}

// mirroringAssertOpeningMessageReachesLateChannelOnly: the message that
// STARTED the conversation reaches channel B, which never showed it — and
// not channel A, which is the surface it was typed on. One rule, per
// destination: the chat lane needs no clause of its own.
func mirroringAssertOpeningMessageReachesLateChannelOnly(t *testing.T, ctx context.Context, rc *controller.ConversationReconciler, srv *httpapi.Server, convName string) {
	t.Helper()
	if _, err := rc.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: convName}}); err != nil {
		t.Fatal(err)
	}
	opening := expectSend(t, srv, "mc-tb", "222", "mirror me")
	if opening.Message.Kind != chat.MsgRelay || opening.Message.Origin != "mc-a" {
		t.Fatalf("the opening message must arrive attributed to the surface it was typed on: %+v", opening.Message)
	}
	if rec := adapterReq(srv, "GET", "/channel/ops?adapter=mc-ta&contract=3&wait=0", nil, "test-adapter-token"); rec.Code != 204 {
		t.Fatalf("the originating surface displayed the message already: %d %s", rec.Code, rec.Body.String())
	}
}

// mirroringAssertThreadedReplyRelaysAndAcksBoth: a threaded reply on channel
// B → same conversation; relay to A (attributed), acks on both. An ADDRESSED
// reply now (channel-output-only design D-i), migrated off the retired
// POST /channel/inbound's threadId shape (design D-f) — correlationId and
// conversationId resolve the same conversation threadId used to.
func mirroringAssertThreadedReplyRelaysAndAcksBoth(t *testing.T, ctx context.Context, srv *httpapi.Server, convName string) {
	t.Helper()
	var conv agentopsv1alpha1.Conversation
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: convName}, &conv); err != nil {
		t.Fatal(err)
	}
	rec := addressedReplyFromCtx(ctx, t, srv, addressedReplySpec{
		Source: "mc-src", Channel: "mc-b", CorrelationID: conv.Spec.CorrelationID, ConversationID: string(conv.UID), Text: "and the disks?", Sender: "operator",
	})
	if rec.Code != 202 {
		t.Fatalf("threaded reply: %d %s", rec.Code, rec.Body.String())
	}
	// the reply and its relay land once the "in.signal" queue's own task
	// (handleReplySignal) has run. The opening input was already settled
	// by /work/done above, so the reply's own submit (task 3.1) is the
	// only thing left on "in.conversation" — Stats is what can still see
	// it, unlike conv.Spec.Inputs, which the submit never touches. The
	// relay assertions below are the stronger proof that it is in fact the
	// reply: its own text reaches channel A.
	drainIngestTasksCtx(ctx, t)
	//nolint:contextcheck // test helper, no request context of its own — same idiom as postSignal/expectSend
	if n := convInputQueueDepth(t, srv); n != 1 {
		t.Fatalf("reply input expected: %d queued", n)
	}
	// channel A: first the attributed relay, then the ack (FIFO). The ack is
	// the NOT-busy variant now: /work/done above already settled the opening
	// run's claim and cleared Inflight synchronously (task 3.3), and the
	// queue-backed Pending check (task 3.1) sees the bus, not a record field
	// only pruned on reconcile — so busyness is accurate the instant the run
	// settles, with no reconcile pass needed to catch up.
	//
	// Attribution is STRUCTURED now: origin and sender are fields, not a "💬
	// <b>…</b>: " prefix the manager composed. Each adapter decides how to mark
	// somebody else's words, so asserting on markup here would be asserting on
	// a decision the manager no longer makes.
	relay := expectSend(t, srv, "mc-ta", "111", "and the disks?")
	if relay.Message.Kind != chat.MsgRelay ||
		relay.Message.Origin != "mc-b" || relay.Message.Sender != "operator" {
		t.Fatalf("relay attribution: %+v", relay.Message)
	}
	//nolint:contextcheck // pre-existing test helper idiom, no request context of its own
	expectSend(t, srv, "mc-ta", "111", "On it")
	// origin channel B: ack only, never a relay of its own message
	//nolint:contextcheck // pre-existing test helper idiom, no request context of its own
	ack := expectSend(t, srv, "mc-tb", "222", "On it")
	if ack.Message.Kind == chat.MsgRelay {
		t.Fatalf("origin channel got a relay: %+v", ack.Message)
	}
	if rec := adapterReq(srv, "GET", "/channel/ops?adapter=mc-tb&contract=3&wait=0", nil, "test-adapter-token"); rec.Code != 204 {
		t.Fatalf("unexpected extra op on origin channel: %d", rec.Code)
	}
}

func TestSignalRoutingBindsPipelineFirst(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-sigpipe")
	mkChannel(t, "sp-chan-a", "sp-ta")
	mkChannel(t, "sp-chan-b", "sp-tb")
	// the source carries no wiring — profile and channels come from the pipeline
	mkSignalSource(t, "sp-src", "sp-sig", "")
	mkPipeline(t, "sp-pipe", []string{"sp-src"}, []string{"sp-chan-a", "sp-chan-b"}, "prof-sigpipe")
	reconcilePipeline(t, "sp-pipe")

	h := apiServer().Handler()
	rec := postSignal(t, h, testMasterToken, "sp-src", []map[string]any{{
		"initiationId": "sp-1", "labels": map[string]string{"alertname": "PipeAlert"}, "payload": "boom",
	}})
	if rec.Code != 202 || !strings.Contains(rec.Body.String(), `"queued":1`) {
		t.Fatalf("signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	var list agentopsv1alpha1.ConversationList
	_ = k8sClient.List(ctx, &list, client.InNamespace(ns))
	var conv *agentopsv1alpha1.Conversation
	for i := range list.Items {
		if list.Items[i].BoundTo("sp-chan-a") {
			conv = &list.Items[i]
		}
	}
	if conv == nil {
		t.Fatal("pipeline-bound alert conversation not created")
	}
	defer cleanupConversation(t, conv.Name)
	if !conv.BoundTo("sp-chan-b") || conv.Spec.ProfileRef.Name != "prof-sigpipe" {
		t.Fatalf("pipeline-first binding wrong: %+v", conv.Spec)
	}
}

func TestBrokenChannelNeverDeadlocks(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-broken")
	mkChannel(t, "bk-good", "bk-tg")
	srv := apiServer()

	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "bk-conv", ns
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-broken"}
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "bk-good"}, {Name: "bk-missing"}}
	seed := agentopsv1alpha1.InputItem{ID: "i1", Type: agentopsv1alpha1.InputTask, Payload: "go"}
	conv.Spec.Inputs = []agentopsv1alpha1.InputItem{seed} //nolint:staticcheck // fixture seeds the legacy field, release N's own dual-read path (D11)
	if err := k8sClient.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}
	defer cleanupConversation(t, "bk-conv")
	// GET /work dispatches by claiming "in.conversation" (task 3.1/3.2), never
	// by reading Spec.Inputs, so the seed must also land on srv's bus.
	submitItem(t, srv, "bk-conv", seed)

	rc := reconcilerWithOps(srv.Ops)
	if _, err := rc.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: "bk-conv"}}); err != nil {
		t.Fatal(err)
	}
	rec := adapterReq(srv, "GET", "/channel/ops?adapter=bk-tg&contract=3&wait=0", nil, "test-adapter-token")
	if rec.Code != 200 {
		t.Fatalf("good channel's ensure-topic expected: %d", rec.Code)
	}
	var op chat.Op
	_ = json.Unmarshal(rec.Body.Bytes(), &op)
	if rec := adapterReq(srv, "POST", fmt.Sprintf("/channel/ops/%s/done", op.ID),
		chat.OpResult{ThreadID: "777"}, "test-adapter-token"); rec.Code != 200 {
		t.Fatalf("done: %d", rec.Code)
	}
	// one binding is enough — the dangling channel never blocks dispatch
	bkID := convoID(t, "bk-conv")
	rec = adapterReq(srv, "GET", "/work?convo="+bkID+"&consumer=it-consumer&wait=0", nil, "")
	if rec.Code != 200 {
		t.Fatalf("dispatch with one broken channel: %d %s", rec.Code, rec.Body.String())
	}
	var unit struct {
		RunID string `json:"runId"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &unit)
	if rec := adapterReq(srv, "POST", "/work/done",
		map[string]any{"convo": bkID, "runId": unit.RunID, "status": "succeeded", "result": "done"}, ""); rec.Code != 200 {
		t.Fatalf("work done: %d", rec.Code)
	}
}

// Delivery belongs to the operator for EVERY conversation, not just mirrored
// ones. Before this, a single-channel conversation posted nothing on its own —
// it relied on the agent curling the transport itself (Channel.delivery
// mode:agent), which meant the agent knew the transport and the runtime held
// the channel's credentials.
func TestSingleChannelResultIsDeliveredByTheOperator(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-sc")
	mkChannel(t, "sc-chan", "sc-tg")
	mkChatSource(t, "sc-src", "sc-chan")
	mkPipeline(t, "sc-pipe", []string{"sc-src"}, []string{"sc-chan"}, "prof-sc")
	reconcilePipeline(t, "sc-pipe")
	srv := apiServer()

	rec := chatSignal(t, srv, "sc-src", "sc-chan", "/sc-pipe single surface")
	if rec.Code != 202 {
		t.Fatalf("inbound: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	var list agentopsv1alpha1.ConversationList
	_ = k8sClient.List(ctx, &list, client.InNamespace(ns))
	var conv *agentopsv1alpha1.Conversation
	for i := range list.Items {
		if list.Items[i].BoundTo("sc-chan") {
			conv = &list.Items[i]
		}
	}
	if conv == nil {
		t.Fatal("conversation not created")
	}
	t.Cleanup(func() { cleanupConversation(t, conv.Name) })

	// reconcile enqueues the ensure-topic op; the adapter reports the thread
	rc := reconcilerWithOps(srv.Ops)
	if _, err := rc.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: conv.Name}}); err != nil {
		t.Fatal(err)
	}
	rec = adapterReq(srv, "GET", "/channel/ops?adapter=sc-tg&contract=3&wait=0", nil, "test-adapter-token")
	var op chat.Op
	_ = json.Unmarshal(rec.Body.Bytes(), &op)
	if op.Kind != chat.OpEnsureTopic {
		t.Fatalf("expected ensure-topic: %+v", op)
	}
	if rec := adapterReq(srv, "POST", fmt.Sprintf("/channel/ops/%s/done", op.ID),
		map[string]any{"threadId": "555"}, "test-adapter-token"); rec.Code != 200 {
		t.Fatalf("topic done: %d", rec.Code)
	}

	rec = adapterReq(srv, "GET", "/work?convo="+string(conv.UID)+"&pod=p-sc&consumer=it-consumer&wait=0", nil, "")
	if rec.Code != 200 {
		t.Fatalf("dispatch: %d %s", rec.Code, rec.Body.String())
	}
	var unit struct {
		RunID      string `json:"runId"`
		PromptText string `json:"promptText"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &unit)
	if !strings.Contains(unit.PromptText, "Do not attempt to send chat messages yourself") {
		t.Fatalf("single-channel prompt must forbid agent-side posting: %.200s", unit.PromptText)
	}

	rec = adapterReq(srv, "POST", "/work/done",
		map[string]any{"convo": string(conv.UID), "runId": unit.RunID, "status": "succeeded", "result": "the single answer"}, "")
	if rec.Code != 200 {
		t.Fatalf("work done: %d %s", rec.Code, rec.Body.String())
	}
	rec = adapterReq(srv, "GET", "/channel/ops?adapter=sc-tg&contract=3&wait=0", nil, "test-adapter-token")
	if rec.Code != 200 {
		t.Fatalf("operator must post the result itself: %d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &op)
	if op.Kind != chat.OpSend || op.ThreadID == nil || *op.ThreadID != "555" || !strings.Contains(opBody(op), "the single answer") {
		t.Fatalf("result send op: %+v", op)
	}
}
