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
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/reconcilers"
)

// Adapter is the ChannelAdapter reconciler's trigger.
type Adapter struct {
	// Commands is the shared processor Reconcile sends its command on.
	Commands *command.Processor
}

// Reconcile sends the reconcile command for one ChannelAdapter.
func (t *Adapter) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, err := command.SendWithContext[contract.ReconcileChannelAdapter, contract.ReconcileResult](t.Commands, ctx,
		contract.ReconcileChannelAdapter{Name: req.Name, Namespace: req.Namespace})
	return resultOf(res), err
}

// Start does nothing: a reconciler runs when the controller manager drives it.
func (t *Adapter) Start(context.Context) error { return nil }

// SetupWithManager wires the controller: adapter CRs, their owned Deployments
// and Services, Channel events (projection inputs) mapped straight to the
// adapter the channel names in spec.adapter, and SignalAdapter events mapped to
// the workload their servedBy points at — without that watch, granting a second
// identity would not re-render the pod that needs the token.
func (t *Adapter) SetupWithManager(mgr ctrl.Manager) error {
	reconcilers.Track("channeladapter", "ChannelAdapter")
	mapChannel := func(_ context.Context, obj client.Object) []ctrl.Request {
		ch, ok := obj.(*agentopsv1alpha1.Channel)
		if !ok || ch.Spec.Adapter == "" {
			return nil
		}
		return []ctrl.Request{{NamespacedName: types.NamespacedName{Namespace: ch.Namespace, Name: ch.Spec.Adapter}}}
	}
	mapSignalAdapter := func(_ context.Context, obj client.Object) []ctrl.Request {
		sa, ok := obj.(*agentopsv1alpha1.SignalAdapter)
		if !ok || sa.Spec.ServedBy == nil || sa.Spec.ServedBy.Name == "" {
			return nil
		}
		return []ctrl.Request{{NamespacedName: types.NamespacedName{Namespace: sa.Namespace, Name: sa.Spec.ServedBy.Name}}}
	}
	err := ctrl.NewControllerManagedBy(mgr).
		For(&agentopsv1alpha1.ChannelAdapter{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Watches(&agentopsv1alpha1.Channel{}, handler.EnqueueRequestsFromMapFunc(mapChannel)).
		Watches(&agentopsv1alpha1.SignalAdapter{}, handler.EnqueueRequestsFromMapFunc(mapSignalAdapter)).
		Complete(t)
	if err != nil {
		return fmt.Errorf("set up the channeladapter controller: %w", err)
	}
	return nil
}
