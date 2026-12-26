package handler

import (
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// linkOf maps a conversation record onto what the rules read of it.
func linkOf(rec *state.ConversationRecord) domain.Link {
	link := domain.Link{ID: rec.ID, Name: rec.Name, CoordinatorRef: rec.CoordinatorRef}
	if rec.CausedBy != nil {
		link.Caused = true
		link.ParentID = rec.CausedBy.Parent
		link.Entry = rec.CausedBy.Entry
	}
	return link
}

// budgetOf maps the budget a Coordinator-root carries; nil for a conversation
// that is not one.
func budgetOf(rec *state.ConversationRecord) *domain.Budget {
	b := rec.Budget
	if b == nil {
		return nil
	}
	return &domain.Budget{MaxAgents: b.MaxAgents, AgentsInvoked: b.AgentsInvoked, MaxParallelMembers: b.MaxParallelMembers}
}

// isHumanInitiated asks the rule about a record: does it carry a signal, and is
// it the chat lane's own.
func isHumanInitiated(rec *state.ConversationRecord) bool {
	if rec.Signal == nil {
		return domain.IsHumanInitiated(domain.OriginAddressed)
	}
	if _, isChat := rec.Signal.Labels[agentopsv1alpha1.LabelChatChannel]; isChat {
		return domain.IsHumanInitiated(domain.OriginChatSignal)
	}
	return domain.IsHumanInitiated(domain.OriginMachineSignal)
}

// projectionOf is the bounded view both reach classes get of a conversation.
func projectionOf(c *state.ConversationRecord) contract.Projection {
	p := contract.Projection{
		Name: c.Name, Title: c.Title, Brief: c.Brief,
		Phase: c.Phase, CloseReason: c.CloseReason,
	}
	if c.CoordinatorRef != "" {
		p.Pipeline = c.CoordinatorRef
	} else if c.PipelineRef != "" {
		p.Pipeline = c.PipelineRef
	}
	return p
}
