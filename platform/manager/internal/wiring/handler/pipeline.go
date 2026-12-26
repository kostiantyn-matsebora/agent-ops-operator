package handler

import (
	"context"
	"fmt"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/domain/capability"
)

// WorkspaceLayoutCheck reports the FIRST workspace-layout cause a resolved
// capability holds, or bad=false when none applies (multi-repo-workspace's
// "An inconsistent declaration is refused at resolution"). The rule belongs
// to the runtimes side; the wiring module is handed it, never imports it.
type WorkspaceLayoutCheck func(ctx context.Context, c client.Reader, namespace string,
	spec agentopsv1alpha1.AgentCapabilitySpec) (reason, message string, bad bool)

// Pipelines validates pipeline wiring and keeps its conditions current, and
// renders the ONE object this system ever creates from a name: the claim on a
// PersistentVolume a persistence binding points at.
//
// Routing itself still creates nothing — it reads Ready pipelines at decision
// time.
//
// There is NO source-exclusivity check here, and adding one back would be a
// regression. A SignalSource is shareable exactly as a Channel is: any number
// of Ready pipelines may list one, and a signal admitted there fans out to
// every one of them, one conversation each. Whether two pipelines watch one
// source is the ADOPTER's decision. The rule that used to live here
// (`sourceConflicts`, oldest claimant wins, newer at Ready=False) existed to
// keep a single invisible default for bare chat messages, and charged every
// source kind for it; that ambiguity is now handled where it actually occurs,
// in the chat lane, by refusing rather than guessing.
type Pipelines struct {
	Client client.Client
	// ConversationsNamespace is where a bound claim renders (split-
	// conversation-namespace, placement rule): a claim is a workload sharing
	// a runtime pod's claims, even though the Pipeline naming it is
	// control-plane wiring read from its own namespace. Empty falls back to
	// the Pipeline's own namespace, which is what every pre-split caller
	// (and every test building this handler directly) still gets.
	ConversationsNamespace string
	// IconSync fetches spec.icon (promoted from the inline
	// AgentCapabilitySpec) when it names something to fetch (entity-icons
	// design D-11). Empty when capabilityRef is set instead — CEL already
	// refuses the two together — so there is nothing to fetch here; the
	// referenced AgentCapability gets its own fetch through its own
	// reconciler. Nil in a test building this handler without one.
	IconSync *iconsync.Syncer
	// WorkspaceLayout is the workspace-layout rule, checked once every ref
	// resolved.
	WorkspaceLayout WorkspaceLayoutCheck
}

// Reconcile validates one Pipeline. It is a pure command handler: its I/O
// uses context.Background() because a pure handler has no ctx to propagate.
func (h *Pipelines) Reconcile(c contract.ReconcilePipeline) (contract.ReconcileResult, error) {
	ctx := context.Background()
	var p agentopsv1alpha1.Pipeline
	key := types.NamespacedName{Namespace: c.Namespace, Name: c.Name}
	if err := h.Client.Get(ctx, key, &p); err != nil {
		return contract.ReconcileResult{}, ignoreNotFound("get pipeline "+key.String(), err)
	}

	missing := h.missingSourcesAndChannels(ctx, &p)
	resolved, missingCapability := h.resolveCapability(ctx, &p)
	missing = append(missing, missingCapability...)

	// STORAGE: the one place naming a resource creates it. A pod cannot mount a
	// PersistentVolume, only a claim on one, so a binding that names a VOLUME
	// requires something to render the claim — and on a Pipeline that something
	// is the manager.
	//
	// A failure here does NOT block the Ready condition below it. The claim is
	// wanted before the first conversation, not before the wiring is valid, and
	// an unwritable claim reported as invalid wiring sends the operator looking
	// at their refs.
	if err := h.ensureBoundClaims(ctx, &p, resolved.Persistence); err != nil {
		missing = append(missing, err.Error())
	}

	patch := client.MergeFrom(p.DeepCopy())
	// MIGRATION (one release): clear a SourceConflict left by a manager that
	// still enforced exclusivity. Deleting the writer does not delete what it
	// already wrote, so without this the condition is IMMORTAL — and it lands
	// exactly on the pipelines this change unblocks, which are the ones whose
	// operators are most likely to look. Seen live on upgrade: a pipeline
	// created seconds before the rollout kept `SourceConflict=True` beside a
	// perfectly valid `Ready=True`.
	apimeta.RemoveStatusCondition(&p.Status.Conditions, "SourceConflict")
	apimeta.SetStatusCondition(&p.Status.Conditions, readyCondition(h.judge(ctx, &p, resolved, missing)))
	iconsync.Apply(&p.Status.Conditions, h.IconSync.Sync(ctx, p.Spec.Icon))
	if err := h.Client.Status().Patch(ctx, &p, patch); err != nil {
		return contract.ReconcileResult{}, fmt.Errorf("patch pipeline %s status: %w", key, err)
	}
	return contract.ReconcileResult{}, nil
}

// judge is the Ready verdict: the dangling references first, and only when
// none dangles, the workspace layout. The layout needs the RESOLVED
// capability, which every ref above already proved readable — checking it
// against a holder with a dangling ref would just repeat that refusal under a
// different name.
func (h *Pipelines) judge(ctx context.Context, p *agentopsv1alpha1.Pipeline,
	resolved agentopsv1alpha1.AgentCapabilitySpec, missing []string) capability.Verdict {

	verdict := capability.Judge(missing)
	if !verdict.Ready {
		return verdict
	}
	if reason, message, bad := h.WorkspaceLayout(ctx, h.Client, p.Namespace, resolved); bad {
		return capability.Verdict{Reason: reason, Message: message}
	}
	return verdict
}

// resolveCapability settles which capability the Pipeline holds and names
// what does not resolve. THE CAPABILITY: either a dangling capabilityRef, or
// neither a capabilityRef nor a profileRef, or — inline — the same refs an
// AgentCapability validates on itself, through the SAME function so the two
// can never check different things.
func (h *Pipelines) resolveCapability(ctx context.Context, p *agentopsv1alpha1.Pipeline) (
	resolved agentopsv1alpha1.AgentCapabilitySpec, missing []string) {

	if p.Spec.AgentRef != nil {
		var ac agentopsv1alpha1.AgentCapability
		if err := h.Client.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: p.Spec.AgentRef.Name}, &ac); err != nil {
			return resolved, []string{"agentcapability/" + p.Spec.AgentRef.Name}
		}
		return ac.Spec, nil
	}
	if p.Spec.ProfileRef == nil {
		return resolved, []string{"profileRef or capabilityRef"}
	}
	resolved = p.Spec.AgentCapabilitySpec
	return resolved, MissingCapabilityRefs(ctx, h.Client, p.Namespace, resolved)
}

// missingSourcesAndChannels names every signalSourceRef and channelRef of p
// that does not resolve.
func (h *Pipelines) missingSourcesAndChannels(ctx context.Context, p *agentopsv1alpha1.Pipeline) []string {
	var missing []string
	for _, ref := range p.Spec.SignalSourceRefs {
		var src agentopsv1alpha1.SignalSource
		if err := h.Client.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: ref.Name}, &src); err != nil {
			missing = append(missing, "signalsource/"+ref.Name)
		}
	}
	for _, ref := range p.Spec.ChannelRefs {
		var ch agentopsv1alpha1.Channel
		if err := h.Client.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: ref.Name}, &ch); err != nil {
			missing = append(missing, "channel/"+ref.Name)
		}
	}
	return missing
}
