// Icon-sync wiring (entity-icons design D-11, task 20.5): a fetch failure
// adds one condition naming it, never touches another condition, and never
// fails reconcile — an icon is cosmetic.
package integration

import (
	"context"
	"testing"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/controller"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/iconfetch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/iconsync"
)

// failingIconSync names a ServiceTemplate the SSRF floor refuses outright
// (loopback) — a real iconfetch.Fetch failing fast and deterministically,
// with no network reached and nothing to mock.
func failingIconSync() *iconsync.Syncer {
	return iconsync.New(stores.Icons, iconfetch.Config{
		ServiceTemplate: "http://127.0.0.1:1/{prefix}/{name}.svg",
		SizeCap:         iconfetch.DefaultSizeCap,
		Timeout:         iconfetch.DefaultTimeout,
	})
}

func TestCoordinatorIconFetchFailureAddsOneConditionAndNeverBlocksReady(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "co-icon-prof")
	co := &agentopsv1alpha1.Coordinator{}
	co.Name, co.Namespace = "co-icon-fail", ns
	co.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: "co-icon-prof"}
	co.Spec.Icon = "mdi:does-not-resolve"
	if err := k8sClient.Create(ctx, co); err != nil {
		t.Fatal(err)
	}

	rc := &controller.CoordinatorReconciler{Client: k8sClient, IconSync: failingIconSync()}
	if _, err := rc.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: co.Name}}); err != nil {
		t.Fatalf("reconcile must not fail on an icon fetch failure: %v", err)
	}

	var got agentopsv1alpha1.Coordinator
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: co.Name}, &got); err != nil {
		t.Fatal(err)
	}
	if !apimeta.IsStatusConditionTrue(got.Status.Conditions, "Ready") {
		t.Fatalf("Ready must be unaffected by an icon fetch failure: %+v", got.Status.Conditions)
	}
	cond := apimeta.FindStatusCondition(got.Status.Conditions, controller.ConditionIconFetched)
	if cond == nil || cond.Status != metav1.ConditionFalse {
		t.Fatalf("want one IconFetched=False condition naming the failure: %+v", got.Status.Conditions)
	}
}
