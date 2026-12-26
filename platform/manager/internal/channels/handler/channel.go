package handler

import (
	"context"
	"fmt"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/adapterkit"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
)

// Channels keeps the Served condition current on every Channel.
type Channels struct {
	Client client.Client
	// Registry resolves in-process (built-in) channel types.
	Registry *Registry
	// IconSync fetches spec.icon when it names something to fetch. Nil in a
	// test building this handler without one — icon fetching is cosmetic.
	IconSync *iconsync.Syncer
	// Checks applies a declared configSchema to a Channel's spec.config.
	Checks adapterkit.SchemaChecks
}

// Reconcile sets Served, and the advisory ConfigValid and IconFetched, on one
// Channel.
func (r *Channels) Reconcile(ctx context.Context, c contract.ReconcileChannel) (contract.ReconcileResult, error) {
	var ch agentopsv1alpha1.Channel
	if err := r.Client.Get(ctx, types.NamespacedName{Namespace: c.Namespace, Name: c.Name}, &ch); err != nil {
		return contract.ReconcileResult{}, wrapErr("read the Channel", client.IgnoreNotFound(err))
	}

	// the adapter CR is both the readiness source and the schema declarer
	adapter := r.adapter(ctx, &ch)
	cond := r.servedCondition(&ch, adapter)

	// advisory: validates spec.config against whatever schema the adapter CR
	// declares, and changes nothing else about serving
	var configCond *metav1.Condition
	if adapter != nil {
		configCond = adapterkit.ValidateAgainstAdapter(adapter.Spec.ConfigSchema, ch.Spec.Config, adapter.Name, r.Checks)
	}

	iconOutcome := r.IconSync.Sync(ctx, ch.Spec.Icon)

	if servedUnchanged(ch.Status.Conditions, cond) && adapterkit.ConfigValidUnchanged(ch.Status.Conditions, configCond) &&
		!iconsync.Changed(ch.Status.Conditions, iconOutcome) {
		return contract.ReconcileResult{}, nil
	}
	patch := client.MergeFrom(ch.DeepCopy())
	apimeta.SetStatusCondition(&ch.Status.Conditions, cond)
	adapterkit.ApplyConfigValid(&ch.Status.Conditions, configCond)
	iconsync.Apply(&ch.Status.Conditions, iconOutcome)
	return contract.ReconcileResult{}, wrapErr("patch the Channel status", r.Client.Status().Patch(ctx, &ch, patch))
}

// servedCondition decides the Served condition: an in-process provider, a
// Ready ChannelAdapter, or an adapter's own report through the status contract.
func (r *Channels) servedCondition(ch *agentopsv1alpha1.Channel, adapter *agentopsv1alpha1.ChannelAdapter) metav1.Condition {
	cond := metav1.Condition{Type: adapterkit.ConditionServed, Status: metav1.ConditionFalse, Reason: "NoServingImplementation",
		Message: fmt.Sprintf("no in-process provider or Ready ChannelAdapter named %q (hand-deployed adapters report per-channel readiness on the Ready condition)", ch.Spec.Adapter)}

	switch {
	case r.Registry != nil && r.Registry.Resolve(ch.Spec.Adapter) != nil:
		cond.Status = metav1.ConditionTrue
		cond.Reason = "InProcessProvider"
		cond.Message = fmt.Sprintf("adapter %q is served in-process by the manager", ch.Spec.Adapter)
	case adapter != nil && apimeta.IsStatusConditionTrue(adapter.Status.Conditions, adapterkit.ConditionReady):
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

// servedUnchanged reports whether the Served condition already says this.
func servedUnchanged(conds []metav1.Condition, want metav1.Condition) bool {
	existing := apimeta.FindStatusCondition(conds, adapterkit.ConditionServed)
	return existing != nil && existing.Status == want.Status && existing.Reason == want.Reason
}

// adapter resolves the ChannelAdapter the channel names in spec.adapter — the
// adapter CR's NAME is the routing key. nil when none exists.
func (r *Channels) adapter(ctx context.Context, ch *agentopsv1alpha1.Channel) *agentopsv1alpha1.ChannelAdapter {
	var a agentopsv1alpha1.ChannelAdapter
	if err := r.Client.Get(ctx, types.NamespacedName{Namespace: ch.Namespace, Name: ch.Spec.Adapter}, &a); err != nil {
		return nil
	}
	return &a
}
