package claimants

import (
	"context"
	"sort"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// Pipeline resolution. EVERY origination resolves the same way: through the
// READY pipelines listing the signal source — a broken pipeline never silently
// swallows routing; its sources behave as unwatched until it is fixed.
//
// A source is SHAREABLE, like a channel. Several Ready pipelines may list one,
// and a signal admitted there opens a conversation on EVERY one of them. So
// resolution is plural by nature and there is no tiebreak anywhere: the
// oldest-claimant rule that used to pick a winner is gone, because there is no
// longer a single winner to pick.
//
// There is deliberately no PipelineForChannel. Channels are shareable too, so
// "which pipeline answers for this channel" has no defensible answer — a
// channel carries conversations; a watched source starts them.

// ReadyPipelines lists Ready pipelines oldest-first (name tiebreak). The order
// is for STABLE OUTPUT — listings, messages, fan-out order — never for
// choosing between pipelines. Exported so a caller attributing MANY
// conversations (a metrics scrape) can list once instead of once per
// conversation.
func ReadyPipelines(ctx context.Context, c client.Reader, namespace string) []agentopsv1alpha1.Pipeline {
	return readyPipelines(ctx, c, namespace)
}

// readyPipelines lists Ready pipelines oldest-first (name tiebreak), for
// stable output order only.
func readyPipelines(ctx context.Context, c client.Reader, namespace string) []agentopsv1alpha1.Pipeline {
	var list agentopsv1alpha1.PipelineList
	if err := c.List(ctx, &list, client.InNamespace(namespace)); err != nil {
		return nil
	}
	var ready []agentopsv1alpha1.Pipeline
	for i := range list.Items {
		if apimeta.IsStatusConditionTrue(list.Items[i].Status.Conditions, "Ready") {
			ready = append(ready, list.Items[i])
		}
	}
	sort.Slice(ready, func(i, j int) bool {
		if !ready[i].CreationTimestamp.Time.Equal(ready[j].CreationTimestamp.Time) {
			return ready[i].CreationTimestamp.Time.Before(ready[j].CreationTimestamp.Time)
		}
		return ready[i].Name < ready[j].Name
	})
	return ready
}

// readyCoordinators lists Ready coordinators oldest-first (name tiebreak), for
// stable output order only — the Coordinator sibling of readyPipelines.
func readyCoordinators(ctx context.Context, c client.Reader, namespace string) []agentopsv1alpha1.Coordinator {
	var list agentopsv1alpha1.CoordinatorList
	if err := c.List(ctx, &list, client.InNamespace(namespace)); err != nil {
		return nil
	}
	var ready []agentopsv1alpha1.Coordinator
	for i := range list.Items {
		if apimeta.IsStatusConditionTrue(list.Items[i].Status.Conditions, "Ready") {
			ready = append(ready, list.Items[i])
		}
	}
	sort.Slice(ready, func(i, j int) bool {
		if !ready[i].CreationTimestamp.Time.Equal(ready[j].CreationTimestamp.Time) {
			return ready[i].CreationTimestamp.Time.Before(ready[j].CreationTimestamp.Time)
		}
		return ready[i].Name < ready[j].Name
	})
	return ready
}

// PipelinesForSource returns EVERY Ready claimant — Pipeline or Coordinator —
// listing a signal source, in stable order — empty when none does (the
// unwatched case, Wired=False).
//
// Plural is the whole point. It replaced a PipelineForSource that returned the
// oldest claimant, which silently decided who answered; a caller that wants one
// answer must now say what it does with several, and the two that do are the
// signal fan-out (all of them) and the bare chat message (refuse unless there
// is exactly one).
//
// A Coordinator claims a source exactly as a Pipeline does — shareable,
// fanned out, counted in Wired (design D-B, coordinator-model). Pipelines are
// listed before Coordinators; each half keeps its own stable order, so a
// namespace with no Coordinator sees byte-identical output to before this
// kind existed.
func PipelinesForSource(ctx context.Context, c client.Reader, namespace, source string) []Claimant {
	var out []Claimant
	for _, p := range readyPipelines(ctx, c, namespace) {
		p := p
		for _, ref := range p.Spec.SignalSourceRefs {
			if ref.Name == source {
				out = append(out, pipelineClaimant{&p})
				break
			}
		}
	}
	for _, co := range readyCoordinators(ctx, c, namespace) {
		co := co
		for _, ref := range co.Spec.SignalSourceRefs {
			if ref.Name == source {
				out = append(out, coordinatorClaimant{&co})
				break
			}
		}
	}
	return out
}

// PipelineForConversation resolves which pipeline a conversation came from.
// It returns nil when that cannot be established.
//
// A conversation RECORDS its origin (spec.pipelineRef, provenance), so the
// usual answer is a read. The binding-matching below is the fallback for
// conversations predating that field, and it MUST stay honest about being
// inference: ambiguous means nil, never "the first plausible one". The only use
// either way is labelling (telemetry, the console); nothing routes on it, so a
// blank answer costs a label rather than a decision.
func PipelineForConversation(ctx context.Context, c client.Reader, namespace string,
	conv *state.ConversationRecord) *agentopsv1alpha1.Pipeline {

	return MatchPipeline(readyPipelines(ctx, c, namespace), conv)
}

// MatchPipeline is PipelineForConversation over an already-listed candidate set.
func MatchPipeline(candidates []agentopsv1alpha1.Pipeline, conv *state.ConversationRecord) *agentopsv1alpha1.Pipeline {
	if conv == nil {
		return nil
	}
	// Recorded origin wins. Inference cannot beat it and must not second-guess
	// it: two pipelines sharing a source and a profile are indistinguishable to
	// the matcher below, which is exactly the case the ref exists for.
	if ref := conv.PipelineRef; ref != "" {
		for i := range candidates {
			if candidates[i].Name == ref {
				cp := candidates[i]
				return &cp
			}
		}
		return nil
	}
	var match *agentopsv1alpha1.Pipeline
	for i := range candidates {
		p := &candidates[i]
		if !wiresLike(p, conv) {
			continue
		}
		if match != nil {
			return nil // ambiguous: two pipelines wire identically
		}
		cp := *p
		match = &cp
	}
	return match
}

// wiresLike reports whether a pipeline's wiring matches a conversation's
// recorded one. Inference over an INLINE capability only: a candidate reached
// through capabilityRef resolves to nothing here on purpose. This is a
// best-effort fallback for conversations predating spec.pipelineRef, nothing
// routes on it, and the honest answer for a candidate this cannot see into is
// "does not match", never a guess.
func wiresLike(p *agentopsv1alpha1.Pipeline, conv *state.ConversationRecord) bool {
	capability := p.InlineCapability()
	return capability.ProfileName() == conv.ProfileRef &&
		sameRefs(p.Spec.ChannelRefs, conv.ChannelRefs) &&
		sameToolsets(capability.Toolsets, conv.Toolsets) &&
		sameMCPConfigs(capability.MCPConfigs, conv.MCPConfigs)
}

// sameRefs compares a pipeline's channel refs with a record's channel names as
// SETS: a conversation's channel set may have gained the surface it originated
// on, and order carries no meaning here.
func sameRefs(a []agentopsv1alpha1.ObjectRef, b []state.Ref) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[string]int{}
	for _, r := range a {
		seen[r.Name]++
	}
	for _, r := range b {
		seen[r]--
	}
	for _, n := range seen {
		if n != 0 {
			return false
		}
	}
	return true
}

// sameToolsets / sameMCPConfigs compare a capability's bindings with a
// record's by their ORDERED refs — order is meaningful (tools concatenate,
// server keys overlay later-wins), so the same set in a different order is a
// different binding.
func sameToolsets(a *agentopsv1alpha1.ToolsetBinding, b *state.ToolsetBinding) bool {
	var ar []agentopsv1alpha1.ObjectRef
	var br []state.Ref
	var am, bm string
	if a != nil {
		ar, am = a.Refs, a.Mode
	}
	if b != nil {
		br, bm = b.Refs, b.Mode
	}
	if len(ar) == 0 && len(br) == 0 {
		return true // neither binds tools: the mode has nothing to compose
	}
	return am == bm && orderedRefsEqual(ar, br)
}

func sameMCPConfigs(a *agentopsv1alpha1.ToolingBinding, b *state.ToolingBinding) bool {
	var ar []agentopsv1alpha1.ObjectRef
	var br []state.Ref
	if a != nil {
		ar = a.Refs
	}
	if b != nil {
		br = b.Refs
	}
	return orderedRefsEqual(ar, br)
}

func orderedRefsEqual(a []agentopsv1alpha1.ObjectRef, b []state.Ref) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i] {
			return false
		}
	}
	return true
}
