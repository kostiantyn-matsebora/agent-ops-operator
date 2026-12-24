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

// iconChanged reports whether applying outcome to conds would change
// anything — the "unattempted" side as much as the attempted one. An object
// whose spec.icon moves OFF a fetched reference (back to an aops: name, or
// cleared) must lose a previously set IconFetched condition, not keep
// reporting a failure (or a success) for a reference it no longer names;
// iconCondition's own (cond, false) for that case is silent by design, so
// the "did anything change" guard has to ask conds directly instead.
func iconChanged(conds []metav1.Condition, outcome iconsync.Outcome) bool {
	cond, ok := iconCondition(outcome)
	if !ok {
		return apimeta.FindStatusCondition(conds, ConditionIconFetched) != nil
	}
	return !conditionEqual(conds, cond)
}

// applyIcon sets or removes the IconFetched condition on conds for outcome —
// the one place both directions of iconChanged are actually carried out, so
// every reconciler's status patch clears a stale condition exactly when
// iconChanged said it would.
func applyIcon(conds *[]metav1.Condition, outcome iconsync.Outcome) {
	if cond, ok := iconCondition(outcome); ok {
		apimeta.SetStatusCondition(conds, cond)
		return
	}
	apimeta.RemoveStatusCondition(conds, ConditionIconFetched)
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
	kind       string
	title      string // the CRD kind's own spelling, for the registration registry
	newObject  func() client.Object
	icon       func(client.Object) string
	conditions func(client.Object) *[]metav1.Condition
}

// iconSyncBindings is every pure-spec kind this controller watches.
func iconSyncBindings() []iconSyncBinding {
	return []iconSyncBinding{
		{
			kind:      "agentcapability",
			title:     "AgentCapability",
			newObject: func() client.Object { return &agentopsv1alpha1.AgentCapability{} },
			icon:      func(o client.Object) string { return o.(*agentopsv1alpha1.AgentCapability).Spec.Icon },
			conditions: func(o client.Object) *[]metav1.Condition {
				return &o.(*agentopsv1alpha1.AgentCapability).Status.Conditions
			},
		},
		{
			kind:      "agentprofile",
			title:     "AgentProfile",
			newObject: func() client.Object { return &agentopsv1alpha1.AgentProfile{} },
			icon:      func(o client.Object) string { return o.(*agentopsv1alpha1.AgentProfile).Spec.Icon },
			conditions: func(o client.Object) *[]metav1.Condition {
				return &o.(*agentopsv1alpha1.AgentProfile).Status.Conditions
			},
		},
		{
			kind:      "agentruntime",
			title:     "AgentRuntime",
			newObject: func() client.Object { return &agentopsv1alpha1.AgentRuntime{} },
			icon:      func(o client.Object) string { return o.(*agentopsv1alpha1.AgentRuntime).Spec.Icon },
			conditions: func(o client.Object) *[]metav1.Condition {
				return &o.(*agentopsv1alpha1.AgentRuntime).Status.Conditions
			},
		},
		{
			kind:      "mcptoolset",
			title:     "MCPToolset",
			newObject: func() client.Object { return &agentopsv1alpha1.MCPToolset{} },
			icon:      func(o client.Object) string { return o.(*agentopsv1alpha1.MCPToolset).Spec.Icon },
			conditions: func(o client.Object) *[]metav1.Condition {
				return &o.(*agentopsv1alpha1.MCPToolset).Status.Conditions
			},
		},
		{
			kind:      "mcpconfig",
			title:     "MCPConfig",
			newObject: func() client.Object { return &agentopsv1alpha1.MCPConfig{} },
			icon:      func(o client.Object) string { return o.(*agentopsv1alpha1.MCPConfig).Spec.Icon },
			conditions: func(o client.Object) *[]metav1.Condition {
				return &o.(*agentopsv1alpha1.MCPConfig).Status.Conditions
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
	outcome := r.Sync.Sync(ctx, r.binding.icon(obj))
	conds := r.binding.conditions(obj)
	if !iconChanged(*conds, outcome) {
		return ctrl.Result{}, nil
	}
	patch := client.MergeFrom(obj.DeepCopyObject().(client.Object))
	applyIcon(conds, outcome)
	return ctrl.Result{}, r.Status().Patch(ctx, obj, patch)
}

// SetupWithManager wires one controller for this instance's own kind.
func (r *IconSyncReconciler) SetupWithManager(mgr ctrl.Manager) error {
	trackReconciler("iconsync-"+r.binding.kind, r.binding.title)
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
