package controller

import (
	"context"
	"fmt"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// ConditionServed answers "does anything serve this channel's type" — the
// channel-level diagnosis for ops silently queueing forever (e.g. a typo'd
// spec.type).
const ConditionServed = "Served"

// ChannelReconciler keeps the Served condition current on every Channel.
type ChannelReconciler struct {
	client.Client
	// Registry resolves in-process (built-in) channel types.
	Registry *chat.Registry
	// AdapterState releases a deleted Channel's own adapter-state keys
	// (state-store-generic-contract design D-4), through the typed
	// collection rather than a raw annotation reach.
	AdapterState state.Collection[string]
	// IconSync fetches spec.icon when it names something to fetch
	// (entity-icons design D-11). Nil in a test building this reconciler
	// without one — icon fetching is cosmetic.
	IconSync *iconsync.Syncer
	// Commands is the shared processor Reconcile sends its command on. main
	// plugs it and calls RegisterCommands; nil (a test) reconciles directly.
	Commands *command.Processor
}

// Reconcile sets Served on one Channel.
func (r *ChannelReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	if r.Commands == nil {
		return r.reconcileChannel(ctx, req)
	}
	return command.Send[ChannelReconcilerCommand, ctrl.Result](r.Commands, ChannelReconcilerCommand{Name: req.Name, Namespace: req.Namespace})
}

// reconcileChannel is the domain pass behind the Reconcile trigger, unchanged.
func (r *ChannelReconciler) reconcileChannel(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var ch agentopsv1alpha1.Channel
	if err := r.Get(ctx, req.NamespacedName, &ch); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// the adapter CR is both the readiness source and the schema declarer
	adapter := r.adapter(ctx, &ch)
	cond := r.servedCondition(&ch, adapter)

	// advisory: validates spec.config against whatever schema the adapter CR
	// declares, and changes nothing else about serving
	var configCond *metav1.Condition
	if adapter != nil {
		configCond = validateAgainstAdapter(adapter.Spec.ConfigSchema, ch.Spec.Config, adapter.Name)
	}

	iconOutcome := r.IconSync.Sync(ctx, ch.Spec.Icon)

	if servedUnchanged(ch.Status.Conditions, cond) && configValidUnchanged(ch.Status.Conditions, configCond) &&
		!iconChanged(ch.Status.Conditions, iconOutcome) {
		return ctrl.Result{}, nil
	}
	patch := client.MergeFrom(ch.DeepCopy())
	apimeta.SetStatusCondition(&ch.Status.Conditions, cond)
	applyConfigValid(&ch.Status.Conditions, configCond)
	applyIcon(&ch.Status.Conditions, iconOutcome)
	return ctrl.Result{}, r.Status().Patch(ctx, &ch, patch)
}

// servedCondition decides the Served condition: an in-process provider, a
// Ready ChannelAdapter, or an adapter's own report through the status contract.
func (r *ChannelReconciler) servedCondition(ch *agentopsv1alpha1.Channel, adapter *agentopsv1alpha1.ChannelAdapter) metav1.Condition {
	cond := metav1.Condition{Type: ConditionServed, Status: metav1.ConditionFalse, Reason: "NoServingImplementation",
		Message: fmt.Sprintf("no in-process provider or Ready ChannelAdapter named %q (hand-deployed adapters report per-channel readiness on the Ready condition)", ch.Spec.Adapter)}

	switch {
	case r.Registry != nil && r.Registry.Resolve(ch.Spec.Adapter) != nil:
		cond.Status = metav1.ConditionTrue
		cond.Reason = "InProcessProvider"
		cond.Message = fmt.Sprintf("adapter %q is served in-process by the manager", ch.Spec.Adapter)
	case adapter != nil && apimeta.IsStatusConditionTrue(adapter.Status.Conditions, ConditionReady):
		cond.Status = metav1.ConditionTrue
		cond.Reason = "AdapterReady"
		cond.Message = fmt.Sprintf("served by ChannelAdapter %q", adapter.Name)
	case isReportedReady(ch.Status.Conditions):
		// a hand-deployed adapter (no CR) proved itself via the status
		// contract — don't contradict it
		cond.Status = metav1.ConditionTrue
		cond.Reason = "AdapterReported"
		cond.Message = "an adapter reported this channel Ready through the contract"
	}
	return cond
}

// isReportedReady reports an adapter having marked the channel Ready itself.
func isReportedReady(conds []metav1.Condition) bool {
	c := apimeta.FindStatusCondition(conds, "Ready")
	return c != nil && c.Status == metav1.ConditionTrue
}

// ChannelReconcilerCommand reconciles one ChannelReconciler subject by name.
type ChannelReconcilerCommand struct{ Name, Namespace string }

// RegisterCommands registers the reconcile handler on the shared processor.
func (r *ChannelReconciler) RegisterCommands() {
	_ = command.Register(r.Commands, func(c ChannelReconcilerCommand) (ctrl.Result, error) {
		return r.reconcileChannel(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: c.Name, Namespace: c.Namespace}})
	})
}

// servedUnchanged reports whether the Served condition already says this.
func servedUnchanged(conds []metav1.Condition, want metav1.Condition) bool {
	existing := apimeta.FindStatusCondition(conds, ConditionServed)
	return existing != nil && existing.Status == want.Status && existing.Reason == want.Reason
}

// configValidUnchanged reports whether ConfigValid already matches, including
// the "should be absent" case.
func configValidUnchanged(conds []metav1.Condition, want *metav1.Condition) bool {
	existing := apimeta.FindStatusCondition(conds, ConditionConfigValid)
	if want == nil {
		return existing == nil
	}
	return existing != nil && existing.Status == want.Status &&
		existing.Reason == want.Reason && existing.Message == want.Message
}

// adapter resolves the ChannelAdapter the channel names in spec.adapter — the
// adapter CR's NAME is the routing key. nil when none exists.
func (r *ChannelReconciler) adapter(ctx context.Context, ch *agentopsv1alpha1.Channel) *agentopsv1alpha1.ChannelAdapter {
	var a agentopsv1alpha1.ChannelAdapter
	if err := r.Get(ctx, types.NamespacedName{Namespace: ch.Namespace, Name: ch.Spec.Adapter}, &a); err != nil {
		return nil
	}
	return &a
}

// SetupWithManager wires the controller: Channels, plus ChannelAdapter events
// mapped onto the channels naming that adapter (readiness transitions flip
// Served without any Channel edit).
func (r *ChannelReconciler) SetupWithManager(mgr ctrl.Manager) error {
	trackReconciler("channel", "Channel")
	mapAdapter := func(ctx context.Context, obj client.Object) []ctrl.Request {
		a, ok := obj.(*agentopsv1alpha1.ChannelAdapter)
		if !ok {
			return nil
		}
		var list agentopsv1alpha1.ChannelList
		if err := r.List(ctx, &list, client.InNamespace(a.Namespace)); err != nil {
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
	// releaseOnDelete is a MapFunc running as a pure side effect, the same
	// shape MapRuntimePodToPending already is (conversation_controller.go):
	// it reads the deleted Channel's own tombstone to release its
	// adapter-state keys and enqueues nothing, since there is no longer a
	// Channel to reconcile.
	releaseOnDelete := func(ctx context.Context, obj client.Object) []ctrl.Request {
		releaseAdapterStateKeys(ctx, r.AdapterState, state.SurfaceChannel, obj)
		return nil
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&agentopsv1alpha1.Channel{}).
		Watches(&agentopsv1alpha1.ChannelAdapter{}, handler.EnqueueRequestsFromMapFunc(mapAdapter)).
		Watches(&agentopsv1alpha1.Channel{}, handler.EnqueueRequestsFromMapFunc(releaseOnDelete),
			builder.WithPredicates(deleteOnlyPredicate())).
		Complete(r)
}
