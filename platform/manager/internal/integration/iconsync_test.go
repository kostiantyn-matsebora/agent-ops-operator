// Icon-sync wiring (entity-icons design D-11, task 20.5): a fetch failure
// adds one condition naming it, never touches another condition, and never
// fails reconcile — an icon is cosmetic.
package integration

import (
	"context"
	"testing"
	"time"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/controller"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconfetch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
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

	if _, err := coordinatorHandler(failingIconSync()).Reconcile(contract.ReconcileCoordinator{Namespace: ns, Name: co.Name}); err != nil {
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

// TestIconSyncControllersAreWiredByAFedManager pins SetupIconSyncControllers
// (one SetupWithManager per pure-spec kind, task 20.4) against a real API
// server with no test calling Reconcile itself — only a live watch standing
// up the five controllers can drive this. An AgentProfile named with a
// reference the SSRF floor refuses outright is enough to prove each watch is
// actually registered, not just that IconSyncReconciler.Reconcile works when
// called by hand.
func TestIconSyncControllersAreWiredByAFedManager(t *testing.T) {
	mgr, err := ctrl.NewManager(testEnv.Config, ctrl.Options{
		Scheme:                 scheme,
		Cache:                  cache.Options{DefaultNamespaces: map[string]cache.Config{ns: {}}},
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
		Controller:             ctrlconfig.Controller{SkipNameValidation: boolPtr(true)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := controller.SetupIconSyncControllers(mgr, failingIconSync()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = mgr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
		}
	})

	p := &agentopsv1alpha1.AgentProfile{}
	p.Name, p.Namespace = "prof-icon-wired", ns
	p.Spec.Repository = &agentopsv1alpha1.RepositorySpec{URL: "https://example.com/repo.git", Ref: "main"}
	p.Spec.Agent = "tester"
	p.Spec.MaxTurns = 5
	p.Spec.OutputFormat = agentopsv1alpha1.OutputFormatNone
	p.Spec.Icon = "mdi:does-not-resolve"
	if err := k8sClient.Create(ctx, p); err != nil {
		t.Fatal(err)
	}

	key := types.NamespacedName{Namespace: ns, Name: p.Name}
	waitFor(t, "the fed manager's own watch to reconcile the icon fetch failure", func() bool {
		var got agentopsv1alpha1.AgentProfile
		if k8sClient.Get(ctx, key, &got) != nil {
			return false
		}
		cond := apimeta.FindStatusCondition(got.Status.Conditions, controller.ConditionIconFetched)
		return cond != nil && cond.Status == metav1.ConditionFalse
	})
}
