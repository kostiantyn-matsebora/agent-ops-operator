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
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/adapterkit"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/reconcilers"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/contract"
)

// Source is the SignalSource reconciler's trigger.
type Source struct {
	// Reader lists the sources an adapter or claimant event maps back to.
	Reader client.Reader
	// AdapterState releases a deleted SignalSource's own adapter-state keys,
	// through the typed collection rather than a raw annotation reach.
	AdapterState state.Collection[string]
	// Commands is the shared processor Reconcile sends its command on.
	Commands *command.Processor
}

// Reconcile sends the reconcile command for one SignalSource.
func (t *Source) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, err := command.SendWithContext[contract.ReconcileSignalSource, contract.ReconcileResult](t.Commands, ctx,
		contract.ReconcileSignalSource{Name: req.Name, Namespace: req.Namespace})
	return resultOf(res), err
}

// Start does nothing: a reconciler runs when the controller manager drives it.
func (t *Source) Start(context.Context) error { return nil }

// SetupWithManager wires the controller: SignalSources, SignalAdapter events
// mapped onto the sources naming that adapter, and Pipeline/Coordinator events
// mapped onto all sources (claim changes flip Wired — a Coordinator claims a
// source exactly as a Pipeline does).
func (t *Source) SetupWithManager(mgr ctrl.Manager) error {
	reconcilers.Track("signalsource", "SignalSource")
	err := ctrl.NewControllerManagedBy(mgr).
		For(&agentopsv1alpha1.SignalSource{}).
		Watches(&agentopsv1alpha1.SignalAdapter{}, handler.EnqueueRequestsFromMapFunc(t.mapAdapter)).
		Watches(&agentopsv1alpha1.Pipeline{}, handler.EnqueueRequestsFromMapFunc(t.mapClaimant)).
		Watches(&agentopsv1alpha1.Coordinator{}, handler.EnqueueRequestsFromMapFunc(t.mapClaimant)).
		Watches(&agentopsv1alpha1.SignalSource{}, handler.EnqueueRequestsFromMapFunc(t.releaseOnDelete),
			builder.WithPredicates(adapterkit.DeleteOnlyPredicate())).
		Complete(t)
	if err != nil {
		return fmt.Errorf("set up the signalsource controller: %w", err)
	}
	return nil
}

// mapAdapter requeues the sources naming the adapter an event is about.
func (t *Source) mapAdapter(ctx context.Context, obj client.Object) []ctrl.Request {
	a, ok := obj.(*agentopsv1alpha1.SignalAdapter)
	if !ok {
		return nil
	}
	var list agentopsv1alpha1.SignalSourceList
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

// mapClaimant requeues every source on any Pipeline or Coordinator event —
// either kind's claim can flip Wired, and a targeted diff of WHICH claim
// changed buys nothing a reconcile of every source doesn't already do cheaply.
func (t *Source) mapClaimant(ctx context.Context, obj client.Object) []ctrl.Request {
	var list agentopsv1alpha1.SignalSourceList
	if err := t.Reader.List(ctx, &list, client.InNamespace(obj.GetNamespace())); err != nil {
		return nil
	}
	reqs := make([]ctrl.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

// releaseOnDelete is a pure side effect reading the deleted SignalSource's own
// tombstone to release its adapter-state keys, enqueueing nothing.
func (t *Source) releaseOnDelete(ctx context.Context, obj client.Object) []ctrl.Request {
	adapterkit.ReleaseAdapterStateKeys(ctx, t.AdapterState, state.SurfaceSignalSource, obj)
	return nil
}
