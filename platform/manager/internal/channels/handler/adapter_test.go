package handler

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
)

// The console rename must not orphan the workload it replaces: reconciling the
// console's ChannelAdapter retires the legacy agentops-adapter-<name>
// Deployment and Service it owns, and leaves a stranger's same-named object
// alone (console-modular-architecture, the upgrade-cleanup finding).

func cleanupAdapter() *agentopsv1alpha1.ChannelAdapter {
	a := &agentopsv1alpha1.ChannelAdapter{}
	a.Name, a.Namespace, a.UID = "console", testNS, "console-uid"
	a.Labels = map[string]string{domain.ProductComponentLabel: domain.ConsoleComponent}
	return a
}

func controllerRef(owner *agentopsv1alpha1.ChannelAdapter) []metav1.OwnerReference {
	if owner == nil {
		return nil
	}
	yes := true
	return []metav1.OwnerReference{{
		APIVersion: agentopsv1alpha1.GroupVersion.String(),
		Kind:       "ChannelAdapter",
		Name:       owner.Name,
		UID:        owner.UID,
		Controller: &yes,
	}}
}

func legacyDeployment(_ *runtime.Scheme, owner *agentopsv1alpha1.ChannelAdapter, name string) *appsv1.Deployment {
	return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
		Name: name, Namespace: testNS, OwnerReferences: controllerRef(owner),
	}}
}

func legacyService(_ *runtime.Scheme, owner *agentopsv1alpha1.ChannelAdapter, name string) *corev1.Service {
	return &corev1.Service{ObjectMeta: metav1.ObjectMeta{
		Name: name, Namespace: testNS, OwnerReferences: controllerRef(owner),
	}}
}

func gone(t *testing.T, c client.Client, obj client.Object, name string) {
	t.Helper()
	err := c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: name}, obj)
	if err == nil {
		t.Fatalf("%s should have been retired, still present", name)
	}
}

func present(t *testing.T, c client.Client, obj client.Object, name string) {
	t.Helper()
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: name}, obj); err != nil {
		t.Fatalf("%s should survive: %v", name, err)
	}
}

func TestRetireLegacyWorkloadRemovesTheOwnedOldNamedObjects(t *testing.T) {
	scheme := closeTestScheme(t)
	adapter := cleanupAdapter()
	legacy := domain.AdapterWorkloadPrefix + adapter.Name
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		adapter,
		legacyDeployment(scheme, adapter, legacy),
		legacyService(scheme, adapter, legacy),
	).Build()
	r := &Adapters{Client: c, Scheme: scheme}

	if err := r.retireLegacyWorkload(context.Background(), adapter, domain.ConsoleBackendWorkload); err != nil {
		t.Fatal(err)
	}
	gone(t, c, &appsv1.Deployment{}, legacy)
	gone(t, c, &corev1.Service{}, legacy)
}

func TestRetireLegacyWorkloadSparesAStrangersSameNamedObject(t *testing.T) {
	scheme := closeTestScheme(t)
	adapter := cleanupAdapter()
	legacy := domain.AdapterWorkloadPrefix + adapter.Name
	// Same name, but controlled by nobody — the reconciler must not delete it.
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		adapter,
		legacyDeployment(scheme, nil, legacy),
		legacyService(scheme, nil, legacy),
	).Build()
	r := &Adapters{Client: c, Scheme: scheme}

	if err := r.retireLegacyWorkload(context.Background(), adapter, domain.ConsoleBackendWorkload); err != nil {
		t.Fatal(err)
	}
	present(t, c, &appsv1.Deployment{}, legacy)
	present(t, c, &corev1.Service{}, legacy)
}

func TestRetireLegacyWorkloadIsANoOpWhenTheNameDidNotChange(t *testing.T) {
	scheme := closeTestScheme(t)
	// An ordinary adapter keeps agentops-adapter-<name>: nothing to retire.
	adapter := &agentopsv1alpha1.ChannelAdapter{}
	adapter.Name, adapter.Namespace = "slack", testNS
	name := domain.AdapterWorkloadPrefix + adapter.Name
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		adapter,
		legacyDeployment(scheme, adapter, name),
	).Build()
	r := &Adapters{Client: c, Scheme: scheme}

	if err := r.retireLegacyWorkload(context.Background(), adapter, name); err != nil {
		t.Fatal(err)
	}
	present(t, c, &appsv1.Deployment{}, name)
}
