package trigger

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/reconcilers"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/contract"
)

// Adapter is the SignalAdapter reconciler's trigger.
type Adapter struct {
	// Commands is the shared processor Reconcile sends its command on.
	Commands *command.Processor
}

// Reconcile sends the reconcile command for one SignalAdapter.
func (t *Adapter) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, err := command.SendWithContext[contract.ReconcileSignalAdapter, contract.ReconcileResult](t.Commands, ctx,
		contract.ReconcileSignalAdapter{Name: req.Name, Namespace: req.Namespace})
	return resultOf(res), err
}

// Start does nothing: a reconciler runs when the controller manager drives it.
func (t *Adapter) Start(context.Context) error { return nil }

// SetupWithManager wires the controller: adapter CRs, their owned Deployments
// and Services, and SignalSource events mapped straight to the adapter the
// source names in spec.adapter.
func (t *Adapter) SetupWithManager(mgr ctrl.Manager) error {
	reconcilers.Track("signaladapter", "SignalAdapter")
	mapSource := func(_ context.Context, obj client.Object) []ctrl.Request {
		src, ok := obj.(*agentopsv1alpha1.SignalSource)
		if !ok || src.Spec.Adapter == "" {
			return nil
		}
		return []ctrl.Request{{NamespacedName: types.NamespacedName{Namespace: src.Namespace, Name: src.Spec.Adapter}}}
	}
	err := ctrl.NewControllerManagedBy(mgr).
		For(&agentopsv1alpha1.SignalAdapter{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Watches(&agentopsv1alpha1.SignalSource{}, handler.EnqueueRequestsFromMapFunc(mapSource)).
		Complete(t)
	if err != nil {
		return fmt.Errorf("set up the signaladapter controller: %w", err)
	}
	return nil
}
