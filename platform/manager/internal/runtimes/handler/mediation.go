package handler

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/mcpcompile"
)

// MediationCondition judges what mediation actually covers for one conversation
// (domain.JudgeMediation) and renders the verdict as the EgressMediated
// condition. nil for a conversation that is not mediated: it makes no claim
// either way.
func MediationCondition(mcp mcpcompile.Result, med *agentopsv1alpha1.EgressMediation) *metav1.Condition {
	if med == nil {
		return nil // not mediated, nothing to claim either way
	}
	verdict := domain.JudgeEndpoints(mcp.Endpoints)
	if mcp.RawConfigMap != "" || mcp.RawSecret != "" {
		verdict = domain.OpaqueMediation()
	}
	status := metav1.ConditionFalse
	if verdict.Enforced {
		status = metav1.ConditionTrue
	}
	return &metav1.Condition{
		Type: domain.ConditionMediated, Status: status, Reason: verdict.Reason, Message: verdict.Message,
	}
}

// ApplyMediationCondition sets or clears the condition on a conversation.
func ApplyMediationCondition(conv *state.ConversationRecord, cond *metav1.Condition) bool {
	if cond == nil {
		// A conversation that is not mediated carries no claim. An install that
		// never enabled the feature must not accumulate a permanent condition
		// about it.
		return conv.RemoveCondition(domain.ConditionMediated)
	}
	return conv.SetCondition(state.Condition{
		Type: cond.Type, Status: string(cond.Status), Reason: cond.Reason, Message: cond.Message,
	})
}
