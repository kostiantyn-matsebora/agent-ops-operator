package handler

import (
	"context"
	"sort"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
)

// The vocabulary's shape, its built-in commands and its revision belong to the
// channels module (channels/domain/vocabulary.go). What stays here is reading
// the ready Pipelines and Coordinators, which is origination's wiring read.

// readyPipelines returns the addressable Pipelines and Coordinators as
// vocabulary entries, sorted by name. Returns nil on a list error so a caller
// can tell it apart from a namespace with none.
//
// READY ONLY: an unready claimant names wiring that does not resolve, and
// offering it invites a request nothing can serve. The listing command and the
// vocabulary must never disagree about this, which is why both come through
// here.
//
// A Coordinator is addressable exactly as a Pipeline is (chat-addressing-discovery,
// chat-signal-origination) — the two kinds share one name space, and this is
// the ONE place either is turned into a vocabulary Entry.
func (r *Router) readyPipelines(ctx context.Context) []channelscontract.Entry {
	var list agentopsv1alpha1.PipelineList
	if err := r.Reader.List(ctx, &list, client.InNamespace(r.Namespaces.Control)); err != nil {
		return nil
	}
	out := make([]channelscontract.Entry, 0, len(list.Items))
	for i := range list.Items {
		p := &list.Items[i]
		if !apimeta.IsStatusConditionTrue(p.Status.Conditions, "Ready") {
			continue
		}
		profile := p.InlineCapability().ProfileName()
		out = append(out, channelscontract.Entry{
			Kind: channelscontract.KindPipeline, Name: p.Name, Position: channelscontract.PositionGeneral,
			Description: profile, Profile: profile, Icon: p.Spec.Icon,
		})
	}
	var coordinators agentopsv1alpha1.CoordinatorList
	if err := r.Reader.List(ctx, &coordinators, client.InNamespace(r.Namespaces.Control)); err != nil {
		return nil
	}
	for i := range coordinators.Items {
		co := &coordinators.Items[i]
		if !apimeta.IsStatusConditionTrue(co.Status.Conditions, "Ready") {
			continue
		}
		profile := co.InlineCapability().ProfileName()
		out = append(out, channelscontract.Entry{
			Kind: channelscontract.KindCoordinator, Name: co.Name, Position: channelscontract.PositionGeneral,
			Description: profile, Profile: profile, Icon: co.Spec.Icon,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Vocabulary builds the published vocabulary and its revision.
//
// NAMESPACE-WIDE, not per-channel, because addressing is: a command naming a
// Pipeline is resolved by name with no claim check, and the originating surface
// is folded into the resulting conversation's bindings. Every Ready Pipeline is
// therefore reachable from every wired surface, and a per-channel vocabulary
// would understate what a person may type.
func (r *Router) Vocabulary(ctx context.Context) channelscontract.Vocabulary {
	entries := append(channelscontract.Builtins(), r.readyPipelines(ctx)...)
	return channelscontract.Vocabulary{Revision: channelscontract.RevisionOf(entries), Entries: entries}
}
