// Adapter-contract integration tests: inbound routing through the shared
// Router, ensure-topic ops landing string thread ids, the pending-topic
// dispatch gate, duplicate completion tolerance, and bearer auth.
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/cmd/manager/httpapi"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	convhandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler"
)

func mkChannel(t *testing.T, name, typ string) {
	t.Helper()
	ch := &agentopsv1alpha1.Channel{}
	ch.Name, ch.Namespace = name, ns
	ch.Spec.Adapter = typ
	ch.Spec.Config = &runtime.RawExtension{Raw: []byte(`{"chatId":"-100","pollingEnabled":true}`)}
	if err := k8sClient.Create(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
}

// adapterHTTPReq is adapterReqCtx/rawAdapterReqCtx's argument bundle (revive's
// argument-limit), the method/path/body/token a call needs beside its context
// and server.
type adapterHTTPReq struct {
	Method string
	Path   string
	Body   any
	Token  string
}

// adapterReq is one HTTP call as an adapter makes it. A GET /channel/ops that
// returns an op is followed by its acknowledgement, so the suite's many "take the
// next op, then report it" flows keep reading as a claim: the adapter's two
// steps (design D-17). rawAdapterReq is the call alone, for a test about what a
// read does by itself.
func adapterReq(srv *httpapi.Server, method, path string, body any, token string) *httptest.ResponseRecorder {
	return adapterReqCtx(context.Background(), srv, adapterHTTPReq{Method: method, Path: path, Body: body, Token: token})
}

// adapterReqCtx is adapterReq, over a caller-supplied context — for the rare
// test helper that already holds one (contextcheck), rather than every one
// of adapterReq's many callers threading a context they have no use for.
func adapterReqCtx(ctx context.Context, srv *httpapi.Server, req adapterHTTPReq) *httptest.ResponseRecorder {
	rec := rawAdapterReqCtx(ctx, srv, req)
	if req.Method == http.MethodGet && strings.HasPrefix(req.Path, "/channel/ops?") && rec.Code == 200 {
		var op struct {
			ID string `json:"id"`
		}
		adapter := ""
		if u, err := url.Parse(req.Path); err == nil {
			adapter = u.Query().Get("adapter")
		}
		if json.Unmarshal(rec.Body.Bytes(), &op) == nil && op.ID != "" && adapter != "" {
			rawAdapterReqCtx(ctx, srv, adapterHTTPReq{
				Method: http.MethodPost, Path: "/channel/ops/" + url.PathEscape(op.ID) + "/ack?adapter=" + url.QueryEscape(adapter), Token: req.Token,
			})
		}
	}
	return rec
}

func rawAdapterReq(srv *httpapi.Server, method, path string, body any, token string) *httptest.ResponseRecorder {
	return rawAdapterReqCtx(context.Background(), srv, adapterHTTPReq{Method: method, Path: path, Body: body, Token: token})
}

func rawAdapterReqCtx(ctx context.Context, srv *httpapi.Server, req adapterHTTPReq) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if req.Body != nil {
		_ = json.NewEncoder(&buf).Encode(req.Body)
	}
	httpReq := httptest.NewRequestWithContext(ctx, req.Method, req.Path, &buf)
	if req.Token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+req.Token)
	}
	rec := httptest.NewRecorder()
	// A signal posted is only ACCEPTED (202) by the endpoint now
	// (async-signal-ingest): it is stored later by the in.signal consumer,
	// and routed after that by the leader's SIGNAL ROUTING consumer. No
	// manager runs here, so drainIngestTasks (suite_test.go) stands in for
	// both, once a test calls it — this just records the "before" snapshot
	// for it to use, exactly as it always recorded one for consumeNewSignals
	// directly, before storage moved behind a queue.
	publishing := req.Method == http.MethodPost && req.Path == "/signal/inbound"
	var before map[string]bool
	if publishing {
		lastServer = srv
		before = signalNames(ctx)
	}
	srv.Handler().ServeHTTP(rec, httpReq)
	if publishing && rec.Code == 202 {
		pendingSignalRouteBefore = before
	}
	return rec
}

func TestChannelAuthRequired(t *testing.T) {
	srv := apiServer()
	if rec := adapterReq(srv, "GET", "/channel/ops?adapter=tg-auth&contract=3&wait=0", nil, ""); rec.Code != 401 {
		t.Fatalf("missing token: %d", rec.Code)
	}
	if rec := adapterReq(srv, "GET", "/channel/ops?adapter=tg-auth&contract=3&wait=0", nil, "wrong"); rec.Code != 401 {
		t.Fatalf("wrong token: %d", rec.Code)
	}
	srv.AdapterToken = ""
	if rec := adapterReq(srv, "GET", "/channel/ops?adapter=tg-auth&contract=3&wait=0", nil, "anything"); rec.Code != 503 {
		t.Fatalf("unconfigured auth must 503: %d", rec.Code)
	}
}

// channel-adapter-contract "An outdated adapter is refused, not served": the
// retired contract value (2, where conversationId still meant the
// correlation key) must not be silently served a conversationId that now
// means something else.
func TestOutdatedContractIsRefused(t *testing.T) {
	srv := apiServer()
	rec := adapterReq(srv, "GET", "/channel/ops?adapter=tg-auth&contract=2&wait=0", nil, "test-adapter-token")
	if rec.Code != 400 {
		t.Fatalf("contract 2 must be refused, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), channelsdomain.ContractVersion) {
		t.Fatalf("the refusal must name the version to build against: %s", rec.Body.String())
	}
}

func TestInboundCreatesConversationAndAckOp(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-inb")
	mkChannel(t, "chan-inb", "tg-inb")
	mkChatSource(t, "src-inb", "chan-inb")
	// a command addresses a PIPELINE — it originates the conversation, so it
	// supplies both the profile and the capabilities. Origination arrives on
	// the SIGNAL path now: the channel carries conversations, it never starts
	// one.
	mkPipeline(t, "inb-pipe", []string{"src-inb"}, []string{"chan-inb"}, "prof-inb")
	reconcilePipeline(t, "inb-pipe")
	srv := apiServer()

	// command naming a known pipeline -> task conversation
	rec := chatSignal(t, srv, "src-inb", "chan-inb", "/inb-pipe check the nodes")
	if rec.Code != 202 {
		t.Fatalf("inbound: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	var list agentopsv1alpha1.ConversationList
	_ = k8sClient.List(ctx, &list)
	var conv *agentopsv1alpha1.Conversation
	for i := range list.Items {
		c := &list.Items[i]
		if c.BoundTo("chan-inb") {
			conv = c
		}
	}
	if conv == nil {
		t.Fatal("task conversation not created")
	}
	if conv.Spec.ProfileRef.Name != "prof-inb" || len(conv.Spec.Inputs) != 1 ||
		conv.Spec.Inputs[0].Type != agentopsv1alpha1.InputTask ||
		inputText(t, conv.Spec.Inputs[0]) != "check the nodes" {
		t.Fatalf("conversation shape: %+v", conv.Spec)
	}

	// /agents listing comes back as a send op on the adapter queue
	rec = chatSignal(t, srv, "src-inb", "chan-inb", "/agents")
	if rec.Code != 202 {
		t.Fatalf("agents inbound: %d", rec.Code)
	}
	drainIngestTasks(t)
	rec = adapterReq(srv, "GET", "/channel/ops?adapter=tg-inb&contract=3&wait=0", nil, "test-adapter-token")
	if rec.Code != 200 {
		t.Fatalf("expected queued send op: %d", rec.Code)
	}
	var op channelshandler.Op
	_ = json.Unmarshal(rec.Body.Bytes(), &op)
	// the listing names PIPELINES: they are what a message can address, and
	// what carries the capabilities the conversation will get. Listing profiles
	// would advertise names a user cannot actually address.
	if op.Kind != channelsdomain.OpSend || !strings.Contains(opBody(op), "/inb-pipe") {
		t.Fatalf("agents send op must list addressable pipelines: %+v", op)
	}
	if strings.Contains(opBody(op), "/prof-inb") {
		t.Fatalf("listing must not advertise profile names: %q", opBody(op))
	}
}

func TestEnsureTopicRoundTripAndDispatchGate(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-topic")
	mkChannel(t, "chan-topic", "tg-topic")
	srv := apiServer()

	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "topic-1", ns
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-topic"}
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "chan-topic"}}
	conv.Spec.Title = "needs a topic"
	conv.Spec.CorrelationID = "corr-topic-1"
	conv.Spec.Inputs = []agentopsv1alpha1.InputItem{{ID: "i1", Type: agentopsv1alpha1.InputTask, Payload: "do"}}
	if err := k8sClient.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}

	// pending topic gates dispatch (inputs stay queued)
	rec := adapterReq(srv, "GET", "/work?convo="+string(conv.UID)+"&wait=0", nil, "")
	if rec.Code != 204 {
		t.Fatalf("dispatch must wait for the thread id: %d %s", rec.Code, rec.Body.String())
	}

	// reconcile enqueues the ensure-topic op on the shared queue
	rc := reconcilerWithOps(srv.Ops)
	if _, err := rc.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: "topic-1"}}); err != nil {
		t.Fatal(err)
	}
	rec = adapterReq(srv, "GET", "/channel/ops?adapter=tg-topic&contract=3&wait=0", nil, "test-adapter-token")
	if rec.Code != 200 {
		t.Fatalf("ensure-topic op expected: %d", rec.Code)
	}
	var op channelshandler.Op
	_ = json.Unmarshal(rec.Body.Bytes(), &op)
	if op.Kind != channelsdomain.OpEnsureTopic || op.Conversation != "topic-1" ||
		op.Topic == nil || op.Topic.Title != "needs a topic" {
		t.Fatalf("op: %+v", op)
	}
	// OPS-9: every op leaving /channel/ops for a known conversation carries
	// its identity and correlationId beside its name.
	if op.ConversationID != string(conv.UID) || op.CorrelationID != "corr-topic-1" {
		t.Fatalf("op must carry the owning conversation's identity and correlationId: %+v", op)
	}

	// adapter completes with a non-numeric thread id (string id space)
	rec = adapterReq(srv, "POST", fmt.Sprintf("/channel/ops/%s/done", op.ID),
		channelsdomain.OpResult{ThreadID: "1234567890.000200"}, "test-adapter-token")
	if rec.Code != 200 {
		t.Fatalf("done: %d %s", rec.Code, rec.Body.String())
	}
	var after agentopsv1alpha1.Conversation
	_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "topic-1"}, &after)
	if tid := after.ThreadFor("chan-topic"); tid == nil || *tid != "1234567890.000200" {
		t.Fatalf("thread binding not landed: %+v", after.Status)
	}

	// duplicate completion is tolerated
	assertDuplicateDoneKeepsThread(t, srv, op.ID)

	// gate lifted — the unit dispatches with the string thread id
	rec = adapterReq(srv, "GET", "/work?convo="+string(conv.UID)+"&wait=0", nil, "")
	if rec.Code != 200 {
		t.Fatalf("dispatch after topic: %d %s", rec.Code, rec.Body.String())
	}
	var unit struct {
		RunID    string  `json:"runId"`
		ThreadID *string `json:"threadId"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &unit)
	if unit.ThreadID == nil || *unit.ThreadID != "1234567890.000200" {
		t.Fatalf("unit threadId: %v", unit.ThreadID)
	}

	// finish the run so the conversation goes idle (keeps the shared pod pool
	// evictable for later tests)
	rec = adapterReq(srv, "POST", "/work/done",
		map[string]any{"convo": string(conv.UID), "runId": unit.RunID, "status": "succeeded", "result": "ok"}, "")
	if rec.Code != 200 {
		t.Fatalf("work done: %d %s", rec.Code, rec.Body.String())
	}
}

// assertDuplicateDoneKeepsThread completes an op a second time with another
// thread id and checks the first binding stands.
func assertDuplicateDoneKeepsThread(t *testing.T, srv *httpapi.Server, opID string) {
	t.Helper()
	rec := adapterReq(srv, "POST", fmt.Sprintf("/channel/ops/%s/done", opID),
		channelsdomain.OpResult{ThreadID: "9999"}, "test-adapter-token")
	if rec.Code != 200 {
		t.Fatalf("duplicate done: %d", rec.Code)
	}
	var after agentopsv1alpha1.Conversation
	_ = k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: "topic-1"}, &after)
	if tid := after.ThreadFor("chan-topic"); tid == nil || *tid != "1234567890.000200" {
		t.Fatalf("duplicate done overwrote thread binding: %v", tid)
	}
}

// A reply now travels addressed, as a chat signal carrying conversationId
// (channel-output-only design D-i) rather than through the retired
// /channel/inbound — ported from this test's own former POST to that route
// (taskInboundMessage, removed with it): the queueing and the busy ack are
// otherwise unchanged.
func TestThreadedReplyQueuesInputWithBusyAck(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-reply")
	mkChannel(t, "chan-reply", "tg-reply")
	mkChatSource(t, "src-reply", "chan-reply")
	srv := apiServer()

	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "reply-1", ns
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-reply"}
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "chan-reply"}}
	conv.Spec.CorrelationID = "corr-reply-1"
	if err := k8sClient.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}
	patch := client.MergeFrom(conv.DeepCopy())
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "chan-reply", ThreadID: "4242"}}
	conv.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "r1", InputIDs: []string{"x"}}
	if err := k8sClient.Status().Patch(ctx, conv, patch); err != nil {
		t.Fatal(err)
	}

	rec := adapterReq(srv, "POST", "/signal/inbound", map[string]any{
		"source": "src-reply",
		"signals": []map[string]any{{
			"initiationId": "corr-reply-1", "conversationId": string(conv.UID), "kind": "chat",
			"payload": "also check the disks", "signalId": "reply-1-msg",
			"labels": map[string]string{"agentops.dev/channel": "chan-reply"},
		}},
	}, "test-adapter-token")
	if rec.Code != 202 {
		t.Fatalf("addressed reply: %d %s", rec.Code, rec.Body.String())
	}
	// async-signal-ingest: /signal/inbound only ACCEPTS synchronously now;
	// the append (the reply input, the busy ack) runs inside the
	// "in.signal" queue's own consumer (handleReplySignal, replysignal.go).
	drainIngestTasks(t)
	var after agentopsv1alpha1.Conversation
	_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "reply-1"}, &after)
	if got := inputsOf(t, &after); len(got) != 1 || got[0].Type != agentopsv1alpha1.InputReply {
		t.Fatalf("reply input expected: %+v", got)
	}

	// busy ack queued for the adapter, addressed to the thread
	rec = adapterReq(srv, "GET", "/channel/ops?adapter=tg-reply&contract=4&wait=0", nil, "test-adapter-token")
	if rec.Code != 200 {
		t.Fatalf("busy ack op expected: %d", rec.Code)
	}
	var op channelshandler.Op
	_ = json.Unmarshal(rec.Body.Bytes(), &op)
	if op.Kind != channelsdomain.OpSend || op.ThreadID == nil || *op.ThreadID != "4242" || !strings.Contains(opBody(op), "Noted") {
		t.Fatalf("busy ack: %+v", op)
	}
}

func TestAdapterStateAndChannelListing(t *testing.T) {
	mkChannel(t, "chan-state", "tg-state")
	srv := apiServer()

	// The listing reads through the cache-backed client, so a Channel created a
	// moment ago may not be visible yet — poll rather than race the informer.
	rec := adapterReq(srv, "GET", "/channel/channels?adapter=tg-state", nil, "test-adapter-token")
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) &&
		!strings.Contains(rec.Body.String(), `"chan-state"`); {
		time.Sleep(100 * time.Millisecond)
		rec = adapterReq(srv, "GET", "/channel/channels?adapter=tg-state", nil, "test-adapter-token")
	}
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"chan-state"`) || !strings.Contains(rec.Body.String(), `"chatId":"-100"`) {
		t.Fatalf("channel listing: %d %s", rec.Code, rec.Body.String())
	}

	if rec = adapterReq(srv, "PUT", "/channel/state/chan-state/offset", map[string]string{"value": "1044"}, "test-adapter-token"); rec.Code != 200 {
		t.Fatalf("state put: %d %s", rec.Code, rec.Body.String())
	}
	rec = adapterReq(srv, "GET", "/channel/state/chan-state/offset", nil, "test-adapter-token")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"1044"`) {
		t.Fatalf("state get: %d %s", rec.Code, rec.Body.String())
	}
}

// opBody is the message body an op would render from, or "" when the op carries
// no message. Assertions are on MEANING — the markup belongs to the adapter.
func opBody(op channelshandler.Op) string {
	if op.Message == nil {
		return ""
	}
	return op.Message.Body
}

// The delivery TTL is STATED by the acknowledgement, not guessed. An adapter
// that sleeps out a transport's backpressure must finish inside it, or the
// manager fails the op: the TTL is the manager's to declare per kind, and the
// adapter's to respect (design D-17). A read changes nothing and states none.
func TestAcknowledgedOpStatesItsDeliveryTTL(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-reclaim")
	mkChannel(t, "chan-reclaim", "tg-reclaim")
	srv := apiServer()

	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "conv-reclaim", ns
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-reclaim"}
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "chan-reclaim"}}
	conv.Spec.Title = "needs a topic"
	if err := k8sClient.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupConversation(t, "conv-reclaim") })

	rc := reconcilerWithOps(srv.Ops)
	if _, err := rc.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: "conv-reclaim"}}); err != nil {
		t.Fatal(err)
	}
	rec := rawAdapterReq(srv, "GET", "/channel/ops?adapter=tg-reclaim&contract=3&wait=0", nil, "test-adapter-token")
	if rec.Code != 200 {
		t.Fatalf("expected an offered op: %d", rec.Code)
	}
	var got struct {
		ID   string `json:"id"`
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ID == "" || got.Kind != string(channelsdomain.OpEnsureTopic) {
		t.Fatalf("the op payload changed shape: %+v", got)
	}
	// Reading changed nothing: the same op is offered again.
	again := rawAdapterReq(srv, "GET", "/channel/ops?adapter=tg-reclaim&contract=3&wait=0", nil, "test-adapter-token")
	if again.Code != 200 || !strings.Contains(again.Body.String(), got.ID) {
		t.Fatalf("a read op must be offered again until acknowledged: %d %s", again.Code, again.Body.String())
	}
	ack := rawAdapterReq(srv, "POST", "/channel/ops/"+url.PathEscape(got.ID)+"/ack?adapter=tg-reclaim", nil, "test-adapter-token")
	if ack.Code != 200 {
		t.Fatalf("ack: %d %s", ack.Code, ack.Body.String())
	}
	var reply struct {
		TTL int `json:"deliveryTtlSeconds"`
	}
	if err := json.Unmarshal(ack.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if want := int((5 * time.Minute).Seconds()); reply.TTL != want { // a topic operation
		t.Fatalf("deliveryTtlSeconds=%d, want %d", reply.TTL, want)
	}
	if gone := rawAdapterReq(srv, "GET", "/channel/ops?adapter=tg-reclaim&contract=3&wait=0", nil, "test-adapter-token"); gone.Code != 204 {
		t.Fatalf("an acknowledged op must never be offered again: %d", gone.Code)
	}
}

// An answer recorded on the conversation but not yet on the thread is now
// VISIBLE. The 2026-08-13 incident ran four and a half hours with 22 threads
// empty and the operator reporting itself healthy, because nothing said the
// replies were owed.
func TestDeliveryPendingSurfacesAnOwedReply(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-owed")
	mkChannel(t, "chan-owed", "tg-owed")
	srv := apiServer()

	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "conv-owed", ns
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-owed"}
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "chan-owed"}}
	if err := k8sClient.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupConversation(t, "conv-owed") })
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "chan-owed", ThreadID: "42", ReadTracked: true}}
	conv.Status.Runs = []agentopsv1alpha1.RunStatus{{
		RunID: "run-1", Status: "succeeded", Result: "the answer", DeliveryTracked: true,
	}}
	if err := k8sClient.Status().Update(ctx, conv); err != nil {
		t.Fatal(err)
	}

	rc := reconcilerWithOps(srv.Ops)
	if _, err := rc.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: "conv-owed"}}); err != nil {
		t.Fatal(err)
	}
	cond := conversationCondition(t, "conv-owed", convhandler.ConditionDeliveryPending)
	if cond == nil || cond.Status != metav1.ConditionTrue {
		t.Fatalf("an undelivered answer must be visible: %+v", cond)
	}
	if !strings.Contains(cond.Message, "chan-owed") {
		t.Fatalf("the condition must name where delivery is owed: %q", cond.Message)
	}

	// The adapter takes it and succeeds; the next reconcile clears the condition.
	rec := adapterReq(srv, "GET", "/channel/ops?adapter=tg-owed&contract=3&wait=0", nil, "test-adapter-token")
	if rec.Code != 200 {
		t.Fatalf("expected the reply op: %d", rec.Code)
	}
	var op channelshandler.Op
	_ = json.Unmarshal(rec.Body.Bytes(), &op)
	if rec := adapterReq(srv, "POST", fmt.Sprintf("/channel/ops/%s/done", op.ID), channelsdomain.OpResult{}, "test-adapter-token"); rec.Code != 200 {
		t.Fatalf("done: %d", rec.Code)
	}
	if _, err := rc.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: "conv-owed"}}); err != nil {
		t.Fatal(err)
	}
	if cond := conversationCondition(t, "conv-owed", convhandler.ConditionDeliveryPending); cond == nil || cond.Status != metav1.ConditionFalse {
		t.Fatalf("a delivered answer must clear the condition: %+v", cond)
	}
}

func conversationCondition(t *testing.T, name, condType string) *metav1.Condition {
	t.Helper()
	var conv agentopsv1alpha1.Conversation
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, &conv); err != nil {
		t.Fatal(err)
	}
	return apimeta.FindStatusCondition(conv.Status.Conditions, condType)
}
