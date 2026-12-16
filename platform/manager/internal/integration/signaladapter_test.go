package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/controller"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/httpapi"
)

// testFloorServiceAccount stands in for the release's floor — the account the
// CHART renders, binds nothing to, and refuses as a binding target. The manager
// receives the name as bootstrap configuration; it never derives it.
const testFloorServiceAccount = "agentops-runtime"

func signalAdapterReconciler() *controller.SignalAdapterReconciler {
	return &controller.SignalAdapterReconciler{
		Client: k8sClient, Scheme: scheme,
		ManagerURL:          "http://manager:8080",
		MasterToken:         testMasterToken,
		FloorServiceAccount: testFloorServiceAccount,
	}
}

func reconcileSignalAdapter(t *testing.T, name string) {
	t.Helper()
	if _, err := signalAdapterReconciler().Reconcile(context.Background(),
		ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: name}}); err != nil {
		t.Fatal(err)
	}
}

// mkSignalAdapter creates a SignalAdapter — its NAME is the type key
// SignalSources select via spec.type.
func mkSignalAdapter(t *testing.T, name string) *agentopsv1alpha1.SignalAdapter {
	t.Helper()
	a := &agentopsv1alpha1.SignalAdapter{}
	a.Name, a.Namespace = name, ns
	a.Spec.Image = "example/signal-adapter:1"
	if err := k8sClient.Create(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	return a
}

func mkSignalSource(t *testing.T, name, sourceType, credSecret string) {
	t.Helper()
	src := &agentopsv1alpha1.SignalSource{}
	src.Name, src.Namespace = name, ns
	src.Spec.Adapter = sourceType
	if credSecret != "" {
		src.Spec.CredentialsSecretRef = &corev1.LocalObjectReference{Name: credSecret}
	}
	if err := k8sClient.Create(context.Background(), src); err != nil {
		t.Fatal(err)
	}
}

// postSignal posts normalized signals for a source with the given token.
// The accept is 202 now (async-signal-ingest) — nothing is stored yet, so
// this only records the "before" snapshot for drainIngestTasks to route
// once a test has drained the in.signal queue, matching rawAdapterReq's own
// (channel_test.go) handling of the same endpoint.
func postSignal(t *testing.T, srv http.Handler, token, source string, signals []map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"source": source, "signals": signals})
	req := httptest.NewRequest("POST", "/signal/inbound", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	before := signalNames(req.Context())
	srv.ServeHTTP(rec, req)
	if rec.Code == 202 {
		pendingSignalRouteBefore = before
	}
	return rec
}

func TestSignalInboundRouting(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-signal")
	mkSignalSource(t, "sig-src", "sig-t", "")
	// pipeline-only wiring: the source routes via its claiming pipeline
	mkPipeline(t, "sig-pipe", []string{"sig-src"}, nil, "prof-signal")
	reconcilePipeline(t, "sig-pipe")
	srv := apiServer()
	h := srv.Handler()

	assertUnwiredSourceDropsSignal(t, h)
	conv := postJobSignalAndFindConversation(t, ctx, h)
	assertJobInputShape(ctx, t, srv, conv)
	assertDuplicateInitiationIDAbsorbedByCooldown(t, h)
	assertRecurrenceIntoSameConversation(t, ctx, conv)
	assertUnknownSourceAndMissingInitiationIDRejected(t, h)
	assertSourceBookkeeping(t, ctx, 2)
}

// assertUnwiredSourceDropsSignal: unwired sources drop signals loudly,
// BEFORE burning cooldown slots.
func assertUnwiredSourceDropsSignal(t *testing.T, h http.Handler) {
	t.Helper()
	mkSignalSource(t, "sig-unwired", "sig-t", "")
	rec0 := postSignal(t, h, testMasterToken, "sig-unwired", []map[string]any{{
		"initiationId": "u-1", "labels": map[string]string{"alertname": "x"},
	}})
	if rec0.Code != 202 {
		t.Fatalf("an unwired signal is accepted, then stored and dropped by the consumer: %d %s", rec0.Code, rec0.Body.String())
	}
	drainIngestTasks(t)
	sig := onlySignalFor(t, "u-1")
	if sig.Status.Phase != agentopsv1alpha1.SignalDropped || sig.Status.Reason != agentopsv1alpha1.SignalDropUnclaimed {
		t.Fatalf("unwired drop expected: %+v", sig.Status)
	}
}

// postJobSignalAndFindConversation posts a job-kind signal with a title
// override and returns the job-lane conversation it opened.
func postJobSignalAndFindConversation(t *testing.T, ctx context.Context, h http.Handler) *agentopsv1alpha1.Conversation {
	t.Helper()
	rec := postSignal(t, h, testMasterToken, "sig-src", []map[string]any{{
		"initiationId": "tick-1", "labels": map[string]string{"alertname": "nightly"},
		"title": "🛠 Nightly job", "payload": "run the nightly checks", "kind": "job",
	}})
	if rec.Code != 202 || !strings.Contains(rec.Body.String(), `"queued":1`) {
		t.Fatalf("inbound: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	var list agentopsv1alpha1.ConversationList
	_ = k8sClient.List(ctx, &list, client.InNamespace(ns))
	var conv *agentopsv1alpha1.Conversation
	for i := range list.Items {
		if list.Items[i].Spec.Title == "🛠 Nightly job" {
			conv = &list.Items[i]
		}
	}
	if conv == nil {
		t.Fatal("job conversation not created")
	}
	if !strings.HasPrefix(conv.Name, "job-") {
		t.Fatalf("job conversation name: %s", conv.Name)
	}
	return conv
}

// assertJobInputShape checks the job input's type, provenance and
// out-of-line payload — read off srv's own "in.conversation" queue
// (task 3.1/3.7), since submitting a job input no longer appends to
// conv.Spec.Inputs.
func assertJobInputShape(ctx context.Context, t *testing.T, srv *httpapi.Server, conv *agentopsv1alpha1.Conversation) {
	t.Helper()
	//nolint:contextcheck // test helper, no request context of its own — same idiom as postSignal/expectSend
	queued := queuedConvInputs(t, srv, conv.Name)
	if len(queued) != 1 {
		t.Fatalf("job input wrong: %+v", queued)
	}
	in := queued[0]
	if in.Type != agentopsv1alpha1.InputJob || in.PayloadRef == nil {
		t.Fatalf("job input wrong: %+v", queued)
	}
	// provenance replaces the job-only jobName: every input records its source
	if in.Origin == nil || in.Origin.Kind != agentopsv1alpha1.OriginSignal ||
		in.Origin.Name != "sig-src" || in.Origin.SignalKind != "job" {
		t.Fatalf("job input origin: %+v", in.Origin)
	}
	var ci agentopsv1alpha1.ConversationInput
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: in.PayloadRef.Name}, &ci); err != nil {
		t.Fatal(err)
	}
	if ci.Spec.Payload != "run the nightly checks" {
		t.Fatalf("payload: %q", ci.Spec.Payload)
	}
}

// assertDuplicateInitiationIDAbsorbedByCooldown: at-least-once safe.
func assertDuplicateInitiationIDAbsorbedByCooldown(t *testing.T, h http.Handler) {
	t.Helper()
	rec := postSignal(t, h, testMasterToken, "sig-src", []map[string]any{{
		"initiationId": "tick-1", "labels": map[string]string{"alertname": "nightly"}, "kind": "job",
	}})
	if rec.Code != 202 {
		t.Fatalf("the duplicate accept: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	if droppedForCooldown(t, "tick-1") != 1 {
		t.Fatalf("the duplicate is stored, then dropped by cooldown: %s", rec.Body.String())
	}
}

// assertRecurrenceIntoSameConversation: the SAME initiationId, with a session
// present, becomes a recurrence input on the open conversation it already
// named — never a new one. A fresh server stands in for "outside the
// source's cooldown" without waiting out its real window: the in-memory
// CooldownBook (httpapi.Server.Cooldowns) that gates re-ingest is per-
// Server, unlike backdateCooldown's own target (the persisted SignalSource
// status) — only a new apiServer() actually bypasses it. The recurrence's
// own submit lands on srv2's bus, never srv's, so it is read back there
// too (task 3.1/3.7) — the ORIGINAL job input stays exactly where
// assertJobInputShape already found it, on srv's own queue, untouched.
func assertRecurrenceIntoSameConversation(t *testing.T, ctx context.Context, conv *agentopsv1alpha1.Conversation) {
	t.Helper()
	patch := client.MergeFrom(conv.DeepCopy())
	conv.Status.SessionID = "sess-sig"
	if err := k8sClient.Status().Patch(ctx, conv, patch); err != nil {
		t.Fatal(err)
	}
	waitForRoutingCacheToObserve(t, conv, conv.ResourceVersion)
	backdateCooldown(t, "sig-src", "tick-1")
	srv2 := apiServer()
	//nolint:contextcheck // pre-existing test helper idiom, no request context of its own
	rec := postSignal(t, srv2.Handler(), testMasterToken, "sig-src", []map[string]any{{
		"initiationId": "tick-1", "labels": map[string]string{"alertname": "nightly"}, "kind": "job",
	}})
	if !strings.Contains(rec.Body.String(), `"queued":1`) {
		t.Fatalf("second tick: %s", rec.Body.String())
	}
	drainIngestTasks(t)
	//nolint:contextcheck // test helper, no request context of its own — same idiom as postSignal/expectSend
	queued := queuedConvInputs(t, srv2, conv.Name)
	if len(queued) != 1 || queued[0].Type != agentopsv1alpha1.InputRecurrence {
		t.Fatalf("recurrence expected: %+v", queued)
	}
}

func assertUnknownSourceAndMissingInitiationIDRejected(t *testing.T, h http.Handler) {
	t.Helper()
	if rec := postSignal(t, h, testMasterToken, "no-such-source", []map[string]any{{"initiationId": "x"}}); rec.Code != 404 {
		t.Fatalf("unknown source: %d", rec.Code)
	}
	if rec := postSignal(t, h, testMasterToken, "sig-src", []map[string]any{{"labels": map[string]string{}}}); rec.Code != 400 {
		t.Fatalf("missing initiationId: %d", rec.Code)
	}
}

// assertSourceBookkeeping: source bookkeeping updated in one place.
func assertSourceBookkeeping(t *testing.T, ctx context.Context, wantReceived int64) {
	t.Helper()
	var src agentopsv1alpha1.SignalSource
	_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "sig-src"}, &src)
	if src.Status.ReceivedTotal != wantReceived || src.Status.LastReceived == nil {
		t.Fatalf("bookkeeping: %+v", src.Status)
	}
}

func TestSignalContractSurface(t *testing.T) {
	mkProfile(t, "prof-sigsurf")
	mkSignalSource(t, "surf-src", "surf-t", "surf-secret")
	h := apiServer().Handler()
	get := func(method, path, token string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// listing carries opaque config slot + credentialEnvPrefix
	rec := get("GET", "/signal/sources?adapter=surf-t", testMasterToken, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), controller.CredentialEnvPrefix("surf-src")) {
		t.Fatalf("sources listing: %d %s", rec.Code, rec.Body.String())
	}

	// cursor state round-trip
	if rec := get("PUT", "/signal/state/surf-src/last-fire", testMasterToken, []byte(`{"value":"2026-08-06T06:00:00Z"}`)); rec.Code != 200 {
		t.Fatalf("state put: %d", rec.Code)
	}
	rec = get("GET", "/signal/state/surf-src/last-fire", testMasterToken, nil)
	if !strings.Contains(rec.Body.String(), "2026-08-06T06:00:00Z") {
		t.Fatalf("state get: %s", rec.Body.String())
	}

	// status reporting lands the Ready condition
	if rec := get("POST", "/signal/sources/surf-src/status", testMasterToken, []byte(`{"ready":false,"reason":"InvalidConfig","message":"schedule is bad"}`)); rec.Code != 200 {
		t.Fatalf("status post: %d", rec.Code)
	}
	var src agentopsv1alpha1.SignalSource
	_ = k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: "surf-src"}, &src)
	ready := apimeta.FindStatusCondition(src.Status.Conditions, "Ready")
	if ready == nil || ready.Status != "False" || ready.Reason != "InvalidConfig" {
		t.Fatalf("ready condition: %+v", src.Status.Conditions)
	}
}

func TestSignalAuthScoping(t *testing.T) {
	mkSignalAdapter(t, "auth-sig")
	mkAdapter(t, "auth-chan") // channel adapter for cross-surface checks
	h := apiServer().Handler()
	get := func(path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	sigTok := chat.DeriveSignalAdapterToken(testMasterToken, "auth-sig")
	chanTok := chat.DeriveAdapterToken(testMasterToken, "auth-chan")

	// own key (the adapter's NAME) OK, cross-key 403
	if rec := get("/signal/sources?adapter=auth-sig", sigTok); rec.Code != 200 {
		t.Fatalf("own type: %d %s", rec.Code, rec.Body.String())
	}
	if rec := get("/signal/sources?adapter=other-type", sigTok); rec.Code != 403 {
		t.Fatalf("cross type: %d", rec.Code)
	}
	// cross-surface tokens are strangers (distinct derivation contexts)
	if rec := get("/signal/sources?adapter=auth-chan", chanTok); rec.Code != 401 {
		t.Fatalf("channel token on signal surface: %d", rec.Code)
	}
	if rec := get("/channel/ops?adapter=auth-sig&contract=3&wait=0", sigTok); rec.Code != 401 {
		t.Fatalf("signal token on channel surface: %d", rec.Code)
	}
	// same-name adapters on both surfaces never share a token
	if chat.DeriveAdapterToken(testMasterToken, "x") == chat.DeriveSignalAdapterToken(testMasterToken, "x") {
		t.Fatal("derivation contexts collide")
	}
	// master keeps full scope on both surfaces
	if rec := get("/signal/sources?adapter=anything", testMasterToken); rec.Code != 200 {
		t.Fatalf("master scope: %d", rec.Code)
	}
}

// TestSignalAdapterInjectsConversationNamespaceInBothLayouts pins
// signal-adapter-lifecycle ADP-10 / split-conversation-namespace decision
// 7: CONVERSATION_NAMESPACE is injected as a literal value beside
// POD_NAMESPACE, equal to it in a single-namespace release and distinct in
// a split one. The adapter's own Deployment stays in the control namespace
// (`ns`) in BOTH cases — only the env value differs.
func TestSignalAdapterInjectsConversationNamespaceInBothLayouts(t *testing.T) {
	for _, tc := range []struct {
		name           string
		adapter        string
		conversationNS string
	}{
		{"split: distinct from POD_NAMESPACE", "cns-split-sig", "agent-ops-conversations"},
		{"single-namespace: equal to POD_NAMESPACE", "cns-equal-sig", ns},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mkSignalAdapter(t, tc.adapter)
			rc := &controller.SignalAdapterReconciler{
				Client: k8sClient, Scheme: scheme,
				ManagerURL:            "http://manager:8080",
				MasterToken:           testMasterToken,
				FloorServiceAccount:   testFloorServiceAccount,
				ConversationNamespace: tc.conversationNS,
			}
			if _, err := rc.Reconcile(context.Background(),
				ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: tc.adapter}}); err != nil {
				t.Fatal(err)
			}

			assertAdapterConversationNamespaceEnv(t, tc.adapter, tc.conversationNS)
		})
	}
}

func assertAdapterConversationNamespaceEnv(t *testing.T, adapter, conversationNS string) {
	t.Helper()
	var deploy appsv1.Deployment
	if err := k8sClient.Get(context.Background(),
		types.NamespacedName{Namespace: ns, Name: controller.SignalAdapterDeploymentName(adapter)}, &deploy); err != nil {
		t.Fatalf("workload not created: %v", err)
	}
	if deploy.Namespace != ns {
		t.Fatalf("the adapter's own Deployment must stay in the control namespace, got %q", deploy.Namespace)
	}
	env := map[string]string{}
	for _, e := range deploy.Spec.Template.Spec.Containers[0].Env {
		env[e.Name] = e.Value
	}
	if env["POD_NAMESPACE"] != "" {
		t.Fatalf("POD_NAMESPACE must come from the downward API, never a literal here: %+v", env)
	}
	if env["CONVERSATION_NAMESPACE"] != conversationNS {
		t.Fatalf("CONVERSATION_NAMESPACE = %q, want %q", env["CONVERSATION_NAMESPACE"], conversationNS)
	}
}

func TestSignalAdapterLifecycle(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-siglife")
	mkSignalSource(t, "life-src-a", "life-sig", "life-secret")
	mkSignalSource(t, "life-src-b", "life-sig", "")
	mkSignalAdapter(t, "life-sig")
	reconcileSignalAdapter(t, "life-sig")

	assertSignalAdapterWorkloadShape(t, ctx)
	assertNoServiceWithoutPort(t, ctx, "life-sig")
	assertSignalSourceServedFlipsWithWiringAndReadiness(t, ctx)
}

func assertSignalAdapterWorkloadShape(t *testing.T, ctx context.Context) {
	t.Helper()
	var deploy appsv1.Deployment
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: controller.SignalAdapterDeploymentName("life-sig")}, &deploy); err != nil {
		t.Fatalf("workload not created: %v", err)
	}
	pod := deploy.Spec.Template.Spec
	if *deploy.Spec.Replicas != 1 || deploy.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
		t.Fatal("singleton not enforced")
	}
	// CHART CONTRACT: the prometheus subchart's Service selects the pod label
	// agentops.dev/signal-adapter=<adapter name>. Renaming this label breaks
	// deployed webhook Services — keep this assertion in sync with any change.
	if deploy.Spec.Template.Labels["agentops.dev/signal-adapter"] != "life-sig" {
		t.Fatalf("chart-consumed pod label missing/renamed: %+v", deploy.Spec.Template.Labels)
	}
	// ZERO AUTHORITY IS NOW THE FLOOR, NOT AN UNMOUNTED TOKEN. An adapter
	// naming no account runs as the account the chart binds nothing to, with
	// its token mounted — an authenticated identity denied every verb, which a
	// pod holding no token cannot be told apart from when a grant was simply
	// forgotten.
	if pod.ServiceAccountName != testFloorServiceAccount {
		t.Fatalf("pod runs as %q, want the floor %q", pod.ServiceAccountName, testFloorServiceAccount)
	}
	if pod.AutomountServiceAccountToken == nil || !*pod.AutomountServiceAccountToken {
		t.Fatal("the floor's token must be mounted")
	}
	assertSignalAdapterContractEnv(t, &pod)
	efs := pod.Containers[0].EnvFrom
	if len(efs) != 1 || efs[0].Prefix != controller.CredentialEnvPrefix("life-src-a") || efs[0].SecretRef.Name != "life-secret" {
		t.Fatalf("projection wrong: %+v", efs)
	}
	var adapter agentopsv1alpha1.SignalAdapter
	_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "life-sig"}, &adapter)
	if adapter.Status.ServedSources != 2 || !apimeta.IsStatusConditionTrue(adapter.Status.Conditions, controller.ConditionDeployed) {
		t.Fatalf("status: %+v", adapter.Status)
	}
}

func assertSignalAdapterContractEnv(t *testing.T, pod *corev1.PodSpec) {
	t.Helper()
	env := map[string]string{}
	for _, e := range pod.Containers[0].Env {
		env[e.Name] = e.Value
	}
	if env["ADAPTER_NAME"] != "life-sig" || env["MANAGER_URL"] == "" {
		t.Fatalf("contract env: %+v", env)
	}
	if _, has := env["LISTEN_ADDR"]; has {
		t.Fatal("LISTEN_ADDR must not be injected without spec.port")
	}
	if env["ADAPTER_TOKEN"] != chat.DeriveSignalAdapterToken(testMasterToken, "life-sig") {
		t.Fatal("ADAPTER_TOKEN is not the signal-context derived token")
	}
}

// assertNoServiceWithoutPort: no inbound port declared → no reconciler-owned
// Service.
func assertNoServiceWithoutPort(t *testing.T, ctx context.Context, adapterName string) {
	t.Helper()
	var svc corev1.Service
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: controller.SignalAdapterDeploymentName(adapterName)}, &svc); err == nil {
		t.Fatal("Service must not be rendered without spec.port")
	}
}

// assertSignalSourceServedFlipsWithWiringAndReadiness: Served flips when the
// named adapter reports Ready, and Wired flips only once a Pipeline claims
// the source (pipeline-only wiring: unclaimed → Wired=False).
func assertSignalSourceServedFlipsWithWiringAndReadiness(t *testing.T, ctx context.Context) {
	t.Helper()
	srcRec := &controller.SignalSourceReconciler{Client: k8sClient, Signals: stores.Signals, Cooldowns: stores.Cooldowns}
	reconcileSrc := func(name string) {
		t.Helper()
		if _, err := srcRec.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: name}}); err != nil {
			t.Fatal(err)
		}
	}
	var src agentopsv1alpha1.SignalSource
	reconcileSrc("life-src-a")
	_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "life-src-a"}, &src)
	if !apimeta.IsStatusConditionFalse(src.Status.Conditions, controller.ConditionServed) {
		t.Fatal("expected Served=False before adapter Ready")
	}
	if !apimeta.IsStatusConditionFalse(src.Status.Conditions, controller.ConditionWired) {
		t.Fatalf("expected Wired=False while unclaimed: %+v", src.Status.Conditions)
	}
	mkProfile(t, "prof-wired")
	mkPipeline(t, "life-wire-pipe", []string{"life-src-a"}, nil, "prof-wired")
	reconcilePipeline(t, "life-wire-pipe")
	reconcileSrc("life-src-a")
	_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "life-src-a"}, &src)
	if w := apimeta.FindStatusCondition(src.Status.Conditions, controller.ConditionWired); w == nil || w.Status != "True" || !strings.Contains(w.Message, "life-wire-pipe") {
		t.Fatalf("Wired should flip True naming the pipeline: %+v", src.Status.Conditions)
	}
	var deploy appsv1.Deployment
	_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: controller.SignalAdapterDeploymentName("life-sig")}, &deploy)
	deploy.Status.AvailableReplicas, deploy.Status.ReadyReplicas, deploy.Status.UpdatedReplicas, deploy.Status.Replicas = 1, 1, 1, 1
	if err := k8sClient.Status().Update(ctx, &deploy); err != nil {
		t.Fatal(err)
	}
	reconcileSignalAdapter(t, "life-sig")
	reconcileSrc("life-src-a")
	_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "life-src-a"}, &src)
	if c := apimeta.FindStatusCondition(src.Status.Conditions, controller.ConditionServed); c == nil || c.Status != "True" || c.Reason != "AdapterReady" {
		t.Fatalf("Served should flip via ready adapter: %+v", src.Status.Conditions)
	}
}

func TestSignalAdapterServiceOwnership(t *testing.T) {
	ctx := context.Background()
	a := &agentopsv1alpha1.SignalAdapter{}
	a.Name, a.Namespace = "svc-sig", ns
	a.Spec.Image = "example/signal-adapter:1"
	port := int32(8080)
	a.Spec.Port = &port
	if err := k8sClient.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	reconcileSignalAdapter(t, "svc-sig")

	// spec.port declared → reconciler owns the Service and injects LISTEN_ADDR
	name := types.NamespacedName{Namespace: ns, Name: controller.SignalAdapterDeploymentName("svc-sig")}
	var svc corev1.Service
	if err := k8sClient.Get(ctx, name, &svc); err != nil {
		t.Fatalf("Service not rendered for ported adapter: %v", err)
	}
	if len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port != 8080 {
		t.Fatalf("service port wrong: %+v", svc.Spec.Ports)
	}
	if svc.Spec.Selector["agentops.dev/signal-adapter"] != "svc-sig" {
		t.Fatalf("selector wrong: %+v", svc.Spec.Selector)
	}
	if len(svc.OwnerReferences) == 0 || svc.OwnerReferences[0].Kind != "SignalAdapter" {
		t.Fatalf("ownerRef missing: %+v", svc.OwnerReferences)
	}
	var deploy appsv1.Deployment
	if err := k8sClient.Get(ctx, name, &deploy); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for _, e := range deploy.Spec.Template.Spec.Containers[0].Env {
		env[e.Name] = e.Value
	}
	if env["LISTEN_ADDR"] != ":8080" {
		t.Fatalf("LISTEN_ADDR not injected: %+v", env)
	}

	// unsetting the port removes the reconciler-owned Service
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "svc-sig"}, a); err != nil {
		t.Fatal(err)
	}
	a.Spec.Port = nil
	if err := k8sClient.Update(ctx, a); err != nil {
		t.Fatal(err)
	}
	reconcileSignalAdapter(t, "svc-sig")
	if err := k8sClient.Get(ctx, name, &svc); err == nil {
		t.Fatal("Service should be removed when spec.port is unset")
	}
}

// EVERY SIGNAL ADAPTER SHARED ONE app.kubernetes.io/name, SO LABEL-GROUPING
// TOOLING (a Hubble service map, a dashboard, kubectl -l) could not tell
// instances apart. app.kubernetes.io/instance now carries the CR name, on
// the Deployment, its Pod template and its Service — additively, alongside
// the unchanged app.kubernetes.io/name and the selector key.
func TestSignalAdapterInstanceLabel(t *testing.T) {
	ctx := context.Background()
	mkSignalAdapter(t, "inst-sig-a")
	reconcileSignalAdapter(t, "inst-sig-a")

	b := &agentopsv1alpha1.SignalAdapter{}
	b.Name, b.Namespace = "inst-sig-b", ns
	b.Spec.Image = "example/signal-adapter:1"
	port := int32(8081)
	b.Spec.Port = &port
	if err := k8sClient.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	reconcileSignalAdapter(t, "inst-sig-b")

	var deployA, deployB appsv1.Deployment
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: controller.SignalAdapterDeploymentName("inst-sig-a")}, &deployA); err != nil {
		t.Fatal(err)
	}
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: controller.SignalAdapterDeploymentName("inst-sig-b")}, &deployB); err != nil {
		t.Fatal(err)
	}
	for _, deploy := range []appsv1.Deployment{deployA, deployB} {
		if deploy.Labels["app.kubernetes.io/name"] != "agentops-signal-adapter" {
			t.Fatalf("app.kubernetes.io/name changed: %+v", deploy.Labels)
		}
	}
	if deployA.Labels["app.kubernetes.io/instance"] != "inst-sig-a" ||
		deployA.Spec.Template.Labels["app.kubernetes.io/instance"] != "inst-sig-a" {
		t.Fatalf("instance label wrong on A: deploy=%+v pod=%+v", deployA.Labels, deployA.Spec.Template.Labels)
	}
	if deployB.Labels["app.kubernetes.io/instance"] != "inst-sig-b" ||
		deployB.Spec.Template.Labels["app.kubernetes.io/instance"] != "inst-sig-b" {
		t.Fatalf("instance label wrong on B: deploy=%+v pod=%+v", deployB.Labels, deployB.Spec.Template.Labels)
	}

	var svcB corev1.Service
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: controller.SignalAdapterDeploymentName("inst-sig-b")}, &svcB); err != nil {
		t.Fatalf("Service not rendered for ported adapter: %v", err)
	}
	if svcB.Labels["app.kubernetes.io/instance"] != "inst-sig-b" {
		t.Fatalf("instance label wrong on Service: %+v", svcB.Labels)
	}
}

// THE IDENTITY IS A REFERENCE, AND THE OPERATOR CREATES NOTHING. This
// reconciler was the only one in the project that created a ServiceAccount, and
// it created accounts it was forbidden from granting anything to.
func TestSignalAdapterNamesItsIdentityAndCreatesNone(t *testing.T) {
	ctx := context.Background()
	a := &agentopsv1alpha1.SignalAdapter{}
	a.Name, a.Namespace = "k8s-sig", ns
	a.Spec.Image = "example/signal-adapter:1"
	a.Spec.ServiceAccountName = "agentops-signal-k8s-events"
	if err := k8sClient.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	reconcileSignalAdapter(t, "k8s-sig")

	var deploy appsv1.Deployment
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: controller.SignalAdapterDeploymentName("k8s-sig")}, &deploy); err != nil {
		t.Fatal(err)
	}
	pod := deploy.Spec.Template.Spec
	if pod.ServiceAccountName != "agentops-signal-k8s-events" {
		t.Fatalf("pod runs as %q, want the account the CR named", pod.ServiceAccountName)
	}
	// Naming an account IS mounting its token: an identity the pod never
	// presents to the API server would be a name rather than a boundary.
	if pod.AutomountServiceAccountToken == nil || !*pod.AutomountServiceAccountToken {
		t.Fatal("the named account's token must be mounted")
	}
	found := false
	for _, e := range pod.Containers[0].Env {
		if e.Name == "POD_NAMESPACE" && e.ValueFrom != nil && e.ValueFrom.FieldRef != nil &&
			e.ValueFrom.FieldRef.FieldPath == "metadata.namespace" {
			found = true
		}
	}
	if !found {
		t.Fatalf("POD_NAMESPACE downward-API env missing: %+v", pod.Containers[0].Env)
	}

	// THE INVARIANT. One line reintroduces this, and nothing else would notice:
	// the account would simply exist, bound to nothing, as six of them did.
	var sa corev1.ServiceAccount
	err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "agentops-signal-k8s-events"}, &sa)
	if err == nil {
		t.Fatal("the operator created a ServiceAccount. It is forbidden from binding RBAC " +
			"to one, so an account it creates is one nobody can grant anything to")
	}
	err = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: controller.SignalAdapterDeploymentName("k8s-sig")}, &sa)
	if err == nil {
		t.Fatal("the operator created a ServiceAccount named after the workload")
	}
}

// Naming none means the FLOOR, not the namespace default and not "no account":
// a pod holding no token cannot be told apart from one whose grant was
// forgotten.
func TestSignalAdapterNamingNoneRunsAsTheFloor(t *testing.T) {
	ctx := context.Background()
	a := &agentopsv1alpha1.SignalAdapter{}
	a.Name, a.Namespace = "floor-sig", ns
	a.Spec.Image = "example/signal-adapter:1"
	if err := k8sClient.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	reconcileSignalAdapter(t, "floor-sig")

	var deploy appsv1.Deployment
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: controller.SignalAdapterDeploymentName("floor-sig")}, &deploy); err != nil {
		t.Fatal(err)
	}
	if got := deploy.Spec.Template.Spec.ServiceAccountName; got != testFloorServiceAccount {
		t.Fatalf("pod runs as %q, want the floor %q", got, testFloorServiceAccount)
	}
}
