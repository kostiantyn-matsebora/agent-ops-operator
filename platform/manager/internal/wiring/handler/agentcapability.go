package handler

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/domain/capability"
)

// readyConditionType is the one condition a wiring holder carries.
const readyConditionType = "Ready"

// AgentCapabilities validates an AgentCapability's own references — the SAME
// check a Pipeline runs on an inline capability, through the same function,
// so a referenced and an inline capability are never validated by two
// different rules.
//
// An AgentCapability wires nothing itself: it carries no signal sources and
// no channels, so there is nothing here to admit or fan out. A capability
// nothing references is INERT, not invalid — that is the ordinary state of
// one meant to be shared.
type AgentCapabilities struct {
	Client client.Client
}

// Reconcile validates one AgentCapability. It is a pure command handler: its
// I/O uses context.Background() because a pure handler has no ctx to
// propagate.
func (h *AgentCapabilities) Reconcile(c contract.ReconcileAgentCapability) (contract.ReconcileResult, error) {
	ctx := context.Background()
	var ac agentopsv1alpha1.AgentCapability
	key := types.NamespacedName{Namespace: c.Namespace, Name: c.Name}
	if err := h.Client.Get(ctx, key, &ac); err != nil {
		return contract.ReconcileResult{}, ignoreNotFound("get agentcapability "+key.String(), err)
	}

	missing := MissingCapabilityRefs(ctx, h.Client, ac.Namespace, ac.Spec)

	patch := client.MergeFrom(ac.DeepCopy())
	apimeta.SetStatusCondition(&ac.Status.Conditions, readyCondition(capability.Judge(missing)))
	if err := h.Client.Status().Patch(ctx, &ac, patch); err != nil {
		return contract.ReconcileResult{}, fmt.Errorf("patch agentcapability %s status: %w", key, err)
	}
	return contract.ReconcileResult{}, nil
}

// ignoreNotFound is the reconcile idiom: an object deleted before its event
// ran is done, any other read error is wrapped with what was being read.
func ignoreNotFound(what string, err error) error {
	if apierrors.IsNotFound(err) {
		return nil
	}
	return fmt.Errorf("%s: %w", what, err)
}

// readyCondition is the Ready condition a verdict earns.
func readyCondition(v capability.Verdict) metav1.Condition {
	status := metav1.ConditionFalse
	if v.Ready {
		status = metav1.ConditionTrue
	}
	return metav1.Condition{Type: readyConditionType, Status: status, Reason: v.Reason, Message: v.Message}
}
