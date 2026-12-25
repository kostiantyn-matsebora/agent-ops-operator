package adapterkit

import (
	"context"
	"fmt"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The reasons of the Ready condition an adapter reports for the object it
// serves.
const (
	// ReasonAdapterReady is the reason of a Ready report that said ready.
	ReasonAdapterReady = "AdapterReady"
	// ReasonAdapterError is the reason of a Ready report that said not ready,
	// until the report names its own.
	ReasonAdapterError = "AdapterError"
)

// ReadyReport is an adapter's report of whether the object it serves works.
type ReadyReport struct {
	Ready   bool
	Reason  string
	Message string
}

// Condition renders the report as the served object's Ready condition: the
// reason defaults from the verdict, and a reported reason overrides it. Shared
// by the channel and signal-source status routes, which receive the same
// report.
func (r ReadyReport) Condition() metav1.Condition {
	cond := metav1.Condition{Type: ConditionReady, Status: metav1.ConditionTrue, Reason: ReasonAdapterReady}
	if !r.Ready {
		cond.Status = metav1.ConditionFalse
		cond.Reason = ReasonAdapterError
	}
	if r.Reason != "" {
		cond.Reason = r.Reason
	}
	cond.Message = r.Message
	return cond
}

// PatchReady sets one Ready condition on an object's status. The caller has
// already fetched obj; conds points into its status.
func PatchReady(ctx context.Context, c client.Client, obj client.Object, conds *[]metav1.Condition, cond metav1.Condition) error {
	snapshot, ok := obj.DeepCopyObject().(client.Object)
	if !ok {
		return fmt.Errorf("snapshot %T: not a client.Object", obj)
	}
	patch := client.MergeFrom(snapshot)
	apimeta.SetStatusCondition(conds, cond)
	if err := c.Status().Patch(ctx, obj, patch); err != nil {
		return fmt.Errorf("patch ready condition: %w", err)
	}
	return nil
}
