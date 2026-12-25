package handler

import (
	"context"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
)

// Claimants answers who claims a signal source and who a name addresses —
// the wiring module's reading of Pipelines and Coordinators, which another
// module asks through the contract and never reads for itself. The CRD is
// mapped to the plain Claimant at this edge.
type Claimants struct {
	Reader client.Reader
	// Control is the namespace the wiring is read from.
	Control string
}

// ForSource lists the Ready claimants of a source, Pipelines before
// Coordinators, each half in its stable order.
func (h *Claimants) ForSource(q contract.ResolveClaimants) (contract.Claimants, error) {
	found := chat.PipelinesForSource(context.Background(), h.Reader, h.Control, q.Source)
	out := contract.Claimants{Items: make([]contract.Claimant, 0, len(found))}
	for _, c := range found {
		out.Items = append(out.Items, claimantOf(c))
	}
	return out, nil
}

// One reads a claimant: an addressed name (a Pipeline, then a Coordinator) or
// one kind and name. Found is false when none exists.
func (h *Claimants) One(q contract.ResolveClaimant) (contract.ResolvedClaimant, error) {
	ctx := context.Background()
	var (
		c   chat.Claimant
		err error
	)
	if q.Kind == "" {
		c, err = chat.ResolveClaimant(ctx, h.Reader, h.Control, q.Name)
	} else {
		c, err = chat.ClaimantByKind(ctx, h.Reader, h.Control, chatKind(q.Kind), q.Name)
	}
	if err != nil || c == nil {
		return contract.ResolvedClaimant{}, err
	}
	return contract.ResolvedClaimant{Found: true, Claimant: claimantOf(c)}, nil
}

func chatKind(kind string) chat.ClaimantKind {
	if kind == contract.ClaimantCoordinator {
		return chat.ClaimantCoordinator
	}
	return chat.ClaimantPipeline
}

func claimantOf(c chat.Claimant) contract.Claimant {
	kind := contract.ClaimantPipeline
	if c.ClaimantKind() == chat.ClaimantCoordinator {
		kind = contract.ClaimantCoordinator
	}
	return contract.Claimant{Kind: kind, Name: c.GetName(), Profile: c.InlineCapability().ProfileName()}
}
