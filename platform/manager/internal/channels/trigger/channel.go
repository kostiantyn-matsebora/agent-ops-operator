package trigger

import (
	"context"
	"fmt"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/adapterkit"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/reconcilers"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// Channel is the Channel reconciler's trigger.
type Channel struct {
	// Reader lists the channels an adapter event maps back to.
	Reader client.Reader
	// AdapterState releases a deleted Channel's own adapter-state keys,
	// through the typed collection rather than a raw annotation reach.
	AdapterState state.Collection[string]
	// Commands is the shared processor Reconcile sends its command on.
	Commands *command.Processor
}

// Reconcile sends the reconcile command for one Channel.
func (t *Channel) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, err := command.SendWithContext[contract.ReconcileChannel, contract.ReconcileResult](t.Commands, ctx,
		contract.ReconcileChannel{Name: req.Name, Namespace: req.Namespace})
	return resultOf(res), err
}

// Start does nothing: a reconciler runs when the controller manager drives it.
func (t *Channel) Start(context.Context) error { return nil }

// SetupWithManager wires the controller: Channels, plus ChannelAdapter events
// mapped onto the channels naming that adapter (readiness transitions flip
// Served without any Channel edit).
func (t *Channel) SetupWithManager(mgr ctrl.Manager) error {
	reconcilers.Track("channel", "Channel")
	err := ctrl.NewControllerManagedBy(mgr).
		For(&agentopsv1alpha1.Channel{}).
		Watches(&agentopsv1alpha1.ChannelAdapter{}, handler.EnqueueRequestsFromMapFunc(t.mapAdapter)).
		Watches(&agentopsv1alpha1.Channel{}, handler.EnqueueRequestsFromMapFunc(t.releaseOnDelete),
			builder.WithPredicates(adapterkit.DeleteOnlyPredicate())).
		Complete(t)
	if err != nil {
		return fmt.Errorf("set up the channel controller: %w", err)
	}
	return nil
}

// mapAdapter requeues the channels naming the adapter an event is about.
func (t *Channel) mapAdapter(ctx context.Context, obj client.Object) []ctrl.Request {
	a, ok := obj.(*agentopsv1alpha1.ChannelAdapter)
	if !ok {
		return nil
	}
	var list agentopsv1alpha1.ChannelList
	if err := t.Reader.List(ctx, &list, client.InNamespace(a.Namespace)); err != nil {
		return nil
	}
	var reqs []ctrl.Request
	for i := range list.Items {
		if list.Items[i].Spec.Adapter == a.Name {
			reqs = append(reqs, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
		}
	}
	return reqs
}

// releaseOnDelete is a pure side effect reading the deleted Channel's own
// tombstone to release its adapter-state keys, enqueueing nothing.
func (t *Channel) releaseOnDelete(ctx context.Context, obj client.Object) []ctrl.Request {
	adapterkit.ReleaseAdapterStateKeys(ctx, t.AdapterState, state.SurfaceChannel, obj)
	return nil
}
