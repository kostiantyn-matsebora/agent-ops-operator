// Package findings is the config module's one query for the cross-object
// problems the console derives itself. It implements the module's contract, so
// the overview can read them without reaching into the module.
package findings

import (
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/domain"
)

// Handler derives the findings over the cluster.
type Handler struct {
	cluster domain.Objects
}

var _ contract.Findings = (*Handler)(nil)

// New builds the handler.
func New(cluster domain.Objects) *Handler { return &Handler{cluster: cluster} }

// Findings runs every cross-object check. The answer is never nil, so it
// encodes as an empty list.
func (h *Handler) Findings() []contract.Finding {
	out := domain.Findings(h.cluster)
	if out == nil {
		return []contract.Finding{}
	}
	return out
}
