package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/adapterkit"
)

// The console end to end, manager-side: the adapter CR the chart ships must
// reconcile into a workload that can reach the API server and a Service the
// browser can hit, its Channel must go Served, and a conversation on a
// console-wired Pipeline must bind a console thread through the ordinary ops
// flow. The console binary itself is tested in console/ — here the question is
// whether the operator gives it what it needs.

func TestConsoleAdapterReconcilesToAReachableWorkload(t *testing.T) {
	ctx := context.Background()
	createConsoleAdapterAndChannel(t, ctx)
	reconcileAdapter(t, "console")

	workload := types.NamespacedName{Namespace: ns, Name: "agentops-console-backend"}
	var deploy appsv1.Deployment
	if err := k8sClient.Get(ctx, workload, &deploy); err != nil {
		t.Fatalf("console workload not created: %v", err)
	}
	assertConsoleWorkloadShape(t, &deploy.Spec.Template.Spec)
	assertConsoleServiceShape(t, ctx, workload)
	assertConsoleChannelServedOnceAvailable(t, ctx, &deploy)
}

// An upgrade from the old agentops-adapter-<name> naming must not orphan the
// objects the rename replaces: the reconciler retires the legacy Deployment
// and Service it owns once the console workload takes its fixed name.
func TestConsoleUpgradeRetiresTheLegacyWorkload(t *testing.T) {
	ctx := context.Background()
	// Reuse the console adapter the sibling test creates (the fixed workload
	// name has one owner); create it if this test runs first.
	adapter := &agentopsv1alpha1.ChannelAdapter{}
	adapter.Name, adapter.Namespace = "console", ns
	adapter.Labels = map[string]string{"app.kubernetes.io/name": "agentops-console"}
	adapter.Spec.Image = "kmatsebora/agentops-console:0.1.0"
	port := int32(8080)
	adapter.Spec.Port = &port
	if err := k8sClient.Create(ctx, adapter); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatal(err)
	}
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "console"}, adapter); err != nil {
		t.Fatal(err)
	}
	yes := true
	owner := metav1.OwnerReference{
		APIVersion: agentopsv1alpha1.GroupVersion.String(), Kind: "ChannelAdapter",
		Name: adapter.Name, UID: adapter.UID, Controller: &yes,
	}
	legacyName := "agentops-adapter-console"
	deploy := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
		Name: legacyName, Namespace: ns, OwnerReferences: []metav1.OwnerReference{owner},
	}}
	deploy.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"app": "legacy-console"}}
	deploy.Spec.Template.ObjectMeta.Labels = map[string]string{"app": "legacy-console"}
	deploy.Spec.Template.Spec.Containers = []corev1.Container{{Name: "console", Image: "old:1"}}
	if err := k8sClient.Create(ctx, deploy); err != nil {
		t.Fatal(err)
	}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{
		Name: legacyName, Namespace: ns, OwnerReferences: []metav1.OwnerReference{owner},
	}}
	svc.Spec.Ports = []corev1.ServicePort{{Port: 8080}}
	svc.Spec.Selector = map[string]string{"app": "legacy-console"}
	if err := k8sClient.Create(ctx, svc); err != nil {
		t.Fatal(err)
	}

	reconcileAdapter(t, "console")

	var goneDeploy appsv1.Deployment
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: legacyName}, &goneDeploy); err == nil {
		t.Fatal("legacy Deployment should have been retired by the rename")
	}
	var goneSvc corev1.Service
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: legacyName}, &goneSvc); err == nil {
		t.Fatal("legacy Service should have been retired by the rename")
	}
	var renamed appsv1.Deployment
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "agentops-console-backend"}, &renamed); err != nil {
		t.Fatalf("renamed workload should exist: %v", err)
	}
}

func createConsoleAdapterAndChannel(t *testing.T, ctx context.Context) {
	t.Helper()
	adapter := &agentopsv1alpha1.ChannelAdapter{}
	adapter.Name, adapter.Namespace = "console", ns
	// The chart's component label is what makes the manager name the workload
	// and Service agentops-console-backend instead of agentops-adapter-console.
	adapter.Labels = map[string]string{"app.kubernetes.io/name": "agentops-console"}
	adapter.Spec.Image = "kmatsebora/agentops-console:0.1.0"
	yes := true
	port := int32(8080)
	// The console reads agentops CRs, so it names the account the CHART grants
	// its read-only Role. Naming it is what mounts the token.
	adapter.Spec.ServiceAccountName = "agentops-console-backend"
	adapter.Spec.Port = &port
	adapter.Spec.Singleton = &yes
	if err := k8sClient.Create(ctx, adapter); err != nil {
		t.Fatal(err)
	}

	// the Channel carries the browser token as an ordinary per-surface credential
	ch := &agentopsv1alpha1.Channel{}
	ch.Name, ch.Namespace = "console", ns
	ch.Spec.Adapter = "console"
	ch.Spec.CredentialsSecretRef = &corev1.LocalObjectReference{Name: "agentops-console-console"}
	ch.Spec.Config = &runtime.RawExtension{Raw: []byte(`{"displayName":"agent-ops console"}`)}
	if err := k8sClient.Create(ctx, ch); err != nil {
		t.Fatal(err)
	}
}

// assertConsoleWorkloadShape: the SA token for the watch cache (granted by
// the chart's Role, never here), scoping and contract env, and the browser
// token arriving by projection, never by an API read.
func assertConsoleWorkloadShape(t *testing.T, pod *corev1.PodSpec) {
	t.Helper()
	if pod.AutomountServiceAccountToken == nil || !*pod.AutomountServiceAccountToken {
		t.Fatal("console needs its SA token mounted — it names the account the chart grants")
	}
	env := map[string]string{}
	hasNamespace := false
	for _, e := range pod.Containers[0].Env {
		env[e.Name] = e.Value
		if e.Name == "POD_NAMESPACE" && e.ValueFrom != nil {
			hasNamespace = true
		}
	}
	if !hasNamespace {
		t.Fatalf("POD_NAMESPACE missing — the console cannot scope its watches: %+v", pod.Containers[0].Env)
	}
	if env["LISTEN_ADDR"] != ":8080" || env["ADAPTER_NAME"] != "console" || env["MANAGER_URL"] == "" {
		t.Fatalf("contract env wrong: %+v", env)
	}
	if env["ADAPTER_TOKEN"] != channelsdomain.DeriveAdapterToken(testMasterToken, "console") {
		t.Fatal("console must receive its own derived contract token")
	}
	prefix := adapterkit.CredentialEnvPrefix("console")
	found := false
	for _, ef := range pod.Containers[0].EnvFrom {
		if ef.Prefix == prefix && ef.SecretRef != nil && ef.SecretRef.Name == "agentops-console-console" {
			found = true
		}
	}
	if !found {
		t.Fatalf("UI token Secret not projected: %+v", pod.Containers[0].EnvFrom)
	}
}

// assertConsoleServiceShape: the browser-facing Service, owned by the
// reconciler.
func assertConsoleServiceShape(t *testing.T, ctx context.Context, workload types.NamespacedName) {
	t.Helper()
	var svc corev1.Service
	if err := k8sClient.Get(ctx, workload, &svc); err != nil {
		t.Fatalf("console Service not rendered: %v", err)
	}
	if len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port != 8080 {
		t.Fatalf("console Service port wrong: %+v", svc.Spec.Ports)
	}
}

// assertConsoleChannelServedOnceAvailable: the Channel is Served once the
// adapter reports available — no kubelet here, so availability is reported
// by hand so the adapter reconciler can compute Ready.
func assertConsoleChannelServedOnceAvailable(t *testing.T, ctx context.Context, deploy *appsv1.Deployment) {
	t.Helper()
	deploy.Status.Replicas = 1
	deploy.Status.ReadyReplicas = 1
	deploy.Status.UpdatedReplicas = 1
	deploy.Status.AvailableReplicas = 1
	if err := k8sClient.Status().Update(ctx, deploy); err != nil {
		t.Fatal(err)
	}
	reconcileAdapter(t, "console")
	chanRec := channelReconciler(channelshandler.NewRegistry())
	if _, err := chanRec.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: "console"}}); err != nil {
		t.Fatal(err)
	}
	var served agentopsv1alpha1.Channel
	_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "console"}, &served)
	if !apimeta.IsStatusConditionTrue(served.Status.Conditions, adapterkit.ConditionServed) {
		t.Fatalf("console Channel should be Served: %+v", served.Status.Conditions)
	}
}

// A conversation on a console-wired Pipeline binds a console thread through
// the same ops flow every adapter uses — the console gets no special path.
func TestConsoleWiredPipelineBindsAConsoleThread(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-console")
	mkChannel(t, "chan-console-ui", "console-ui")
	mkChatSource(t, "src-console", "chan-console-ui")
	mkPipeline(t, "console-pipe", []string{"src-console"}, []string{"chan-console-ui"}, "prof-console")
	reconcilePipeline(t, "console-pipe")
	srv := apiServer()

	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "console-conv", ns
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-console"}
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "chan-console-ui"}}
	conv.Spec.Title = "watch me"
	conv.Spec.Inputs = []agentopsv1alpha1.InputItem{{ID: "i1", Type: agentopsv1alpha1.InputTask, Payload: "do"}}
	// an addressed reply (design D-i) needs a correlationId to reply against —
	// set at creation, the same as every real origination would have it.
	conv.Spec.CorrelationID = "corr-console-1"
	if err := k8sClient.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}

	rc := reconcilerWithOps(srv.Ops)
	if _, err := rc.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: "console-conv"}}); err != nil {
		t.Fatal(err)
	}
	rec := adapterReq(srv, "GET", "/channel/ops?adapter=console-ui&contract=3&wait=0", nil, testMasterToken)
	if rec.Code != 200 {
		t.Fatalf("ensure-topic op expected for the console: %d", rec.Code)
	}
	var op channelshandler.Op
	_ = json.Unmarshal(rec.Body.Bytes(), &op)
	if op.Kind != channelsdomain.OpEnsureTopic || op.Conversation != "console-conv" {
		t.Fatalf("op: %+v", op)
	}

	// the console completes with its deterministic, UID-derived thread id —
	// an opaque string like any other adapter's
	var created agentopsv1alpha1.Conversation
	_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "console-conv"}, &created)
	threadID := "console-" + string(created.UID)
	rec = adapterReq(srv, "POST", fmt.Sprintf("/channel/ops/%s/done", op.ID),
		channelsdomain.OpResult{ThreadID: threadID}, testMasterToken)
	if rec.Code != 200 {
		t.Fatalf("done: %d %s", rec.Code, rec.Body.String())
	}
	var after agentopsv1alpha1.Conversation
	_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "console-conv"}, &after)
	tid := after.ThreadFor("chan-console-ui")
	if tid == nil || *tid != threadID {
		t.Fatalf("console thread binding not landed: %+v", after.Status)
	}

	// and a message typed in the UI continues the conversation like any
	// addressed reply (design D-i, channel-output-only migrated this off the
	// retired POST /channel/inbound)
	rec = addressedReply(t, srv, addressedReplySpec{
		Source: "src-console", Channel: "chan-console-ui", CorrelationID: created.Spec.CorrelationID, ConversationID: string(created.UID), Text: "also check the disks",
	})
	if rec.Code != 202 {
		t.Fatalf("console inbound: %d %s", rec.Code, rec.Body.String())
	}
	// the reply lands once the "in.signal" queue's own task
	// (handleReplySignal) has run.
	drainIngestTasks(t)
	_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "console-conv"}, &after)
	all := inputsOf(t, &after)
	last := all[len(all)-1]
	if last.Type != agentopsv1alpha1.InputReply || last.Payload != "also check the disks" {
		t.Fatalf("UI message did not enter the queue as a reply: %+v", all)
	}
}
