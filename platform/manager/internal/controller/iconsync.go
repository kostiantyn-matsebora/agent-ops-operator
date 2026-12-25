package controller

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
)

// ConditionIconFetched is the IconFetched condition type, owned by
// foundation/iconsync and re-exported for the integration tier.
const ConditionIconFetched = iconsync.ConditionIconFetched

func iconCondition(outcome iconsync.Outcome) (metav1.Condition, bool) {
	return iconsync.Condition(outcome)
}

func iconChanged(conds []metav1.Condition, outcome iconsync.Outcome) bool {
	return iconsync.Changed(conds, outcome)
}

func applyIcon(conds *[]metav1.Condition, outcome iconsync.Outcome) {
	iconsync.Apply(conds, outcome)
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
