package controller

import (
	"context"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/iconsync"
)

// ConditionIconFetched is the one Condition entity-icons design D-11 adds to
// any object whose spec.icon names a reference the manager must fetch. An
// object naming an aops: reference or none at all never gains it — the
// iconsync.Outcome it comes from reports Attempted=false for both, same as
// for a reference the library already holds.
const ConditionIconFetched = "IconFetched"

// iconCondition turns one Sync outcome into the Condition D-11 asks for
// ("either way the object's own Conditions gains one entry naming the
// failure"), or reports there is nothing to set at all.
func iconCondition(outcome iconsync.Outcome) (metav1.Condition, bool) {
	if !outcome.Attempted {
		return metav1.Condition{}, false
	}
	if outcome.Failed {
		return metav1.Condition{
			Type: ConditionIconFetched, Status: metav1.ConditionFalse,
			Reason: "FetchFailed", Message: outcome.Message,
		}, true
	}
	return metav1.Condition{Type: ConditionIconFetched, Status: metav1.ConditionTrue, Reason: "Fetched"}, true
}

// conditionEqual reports whether conds already carries want in full (status,
// reason and message) — extends a reconciler's own "did anything change"
// guard (channel_controller.go, signalsource_controller.go) to the
// icon-fetch condition without duplicating that guard's own logic.
func conditionEqual(conds []metav1.Condition, want metav1.Condition) bool {
	existing := apimeta.FindStatusCondition(conds, want.Type)
	if existing == nil {
		return false
	}
	return existing.Status == want.Status && existing.Reason == want.Reason && existing.Message == want.Message
}

// iconSyncBinding is one of the five pure-spec kinds' binding into
// IconSyncReconciler (entity-icons design D-11, task 20.4): "AgentCapability,
// AgentProfile, AgentRuntime, MCPToolset, MCPConfig gain a small shared
// controller instead, one Reconcile parameterized by GVK, since none has a
// reconcile loop today [that already visits spec.icon]." AgentCapability
// does carry an earlier, unrelated validation reconciler
// (agentcapability_controller.go) — this is a second, independent
// controller over the same kind, for a second, independent purpose.
type iconSyncBinding struct {
	kind         string
	newObject    func() client.Object
	icon         func(client.Object) string
	setCondition func(client.Object, metav1.Condition)
}

// iconSyncBindings is every pure-spec kind this controller watches.
func iconSyncBindings() []iconSyncBinding {
	return []iconSyncBinding{
		{
			kind:      "agentcapability",
			newObject: func() client.Object { return &agentopsv1alpha1.AgentCapability{} },
			icon:      func(o client.Object) string { return o.(*agentopsv1alpha1.AgentCapability).Spec.Icon },
			setCondition: func(o client.Object, c metav1.Condition) {
				obj := o.(*agentopsv1alpha1.AgentCapability)
				apimeta.SetStatusCondition(&obj.Status.Conditions, c)
			},
		},
		{
			kind:      "agentprofile",
			newObject: func() client.Object { return &agentopsv1alpha1.AgentProfile{} },
			icon:      func(o client.Object) string { return o.(*agentopsv1alpha1.AgentProfile).Spec.Icon },
			setCondition: func(o client.Object, c metav1.Condition) {
				obj := o.(*agentopsv1alpha1.AgentProfile)
				apimeta.SetStatusCondition(&obj.Status.Conditions, c)
			},
		},
		{
			kind:      "agentruntime",
			newObject: func() client.Object { return &agentopsv1alpha1.AgentRuntime{} },
			icon:      func(o client.Object) string { return o.(*agentopsv1alpha1.AgentRuntime).Spec.Icon },
			setCondition: func(o client.Object, c metav1.Condition) {
				obj := o.(*agentopsv1alpha1.AgentRuntime)
				apimeta.SetStatusCondition(&obj.Status.Conditions, c)
			},
		},
		{
			kind:      "mcptoolset",
			newObject: func() client.Object { return &agentopsv1alpha1.MCPToolset{} },
			icon:      func(o client.Object) string { return o.(*agentopsv1alpha1.MCPToolset).Spec.Icon },
			setCondition: func(o client.Object, c metav1.Condition) {
				obj := o.(*agentopsv1alpha1.MCPToolset)
				apimeta.SetStatusCondition(&obj.Status.Conditions, c)
			},
		},
		{
			kind:      "mcpconfig",
			newObject: func() client.Object { return &agentopsv1alpha1.MCPConfig{} },
			icon:      func(o client.Object) string { return o.(*agentopsv1alpha1.MCPConfig).Spec.Icon },
			setCondition: func(o client.Object, c metav1.Condition) {
				obj := o.(*agentopsv1alpha1.MCPConfig)
				apimeta.SetStatusCondition(&obj.Status.Conditions, c)
			},
		},
	}
}

// IconSyncReconciler is the one Reconcile the five pure-spec kinds share,
// one instance per kind (SetupIconSyncControllers below), each its own
// controller with its own watch and work queue.
type IconSyncReconciler struct {
	client.Client
	Sync    *iconsync.Syncer
	binding iconSyncBinding
}

// Reconcile fetches binding.icon(obj) if it needs fetching, and records the
// outcome as a Condition if there is one to record. Never touches anything
// else about the object — icon fetching is cosmetic, D-11's reconcile never
// blocks on it.
func (r *IconSyncReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	obj := r.binding.newObject()
	if err := r.Get(ctx, req.NamespacedName, obj); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	cond, ok := iconCondition(r.Sync.Sync(ctx, r.binding.icon(obj)))
	if !ok {
		return ctrl.Result{}, nil
	}
	patch := client.MergeFrom(obj.DeepCopyObject().(client.Object))
	r.binding.setCondition(obj, cond)
	return ctrl.Result{}, r.Status().Patch(ctx, obj, patch)
}

// SetupWithManager wires one controller for this instance's own kind.
func (r *IconSyncReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(r.binding.newObject()).
		Named("iconsync-" + r.binding.kind).
		Complete(r)
}

// SetupIconSyncControllers registers one IconSyncReconciler per pure-spec
// kind, all sharing sync — so ten objects of any mix of these five kinds
// naming the same reference still cost one fetch (iconsync.Syncer's own
// dedup, not anything this function adds).
func SetupIconSyncControllers(mgr ctrl.Manager, sync *iconsync.Syncer) error {
	for _, binding := range iconSyncBindings() {
		r := &IconSyncReconciler{Client: mgr.GetClient(), Sync: sync, binding: binding}
		if err := r.SetupWithManager(mgr); err != nil {
			return err
		}
	}
	return nil
}
