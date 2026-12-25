package runtimepod

import (
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/domain"
)

// Resolved is the execution backend chosen for a profile: the pod config, plus
// the facts about it that callers other than the pod builder need.
type Resolved struct {
	Config Config
	// ContextStorage declares where the runtime keeps conversation context.
	// Empty when no AgentRuntime CR was found, i.e. the bootstrap fallback.
	ContextStorage agentopsv1alpha1.ContextStorage
	// ContextSync is the runtime's declaration of what to keep durable when the
	// live context lives on pod-local storage. Nil means today's behaviour: the
	// context volume mounted directly, no sidecar.
	ContextSync *agentopsv1alpha1.ContextSync
	// EgressMediation is the runtime's declaration that the agent's egress is
	// redirected through an enforcing proxy. Nil means today's pod: the agent
	// reaches whatever the network reaches.
	EgressMediation *agentopsv1alpha1.EgressMediation
	// ActingCoordinator is the Coordinator a MEMBER conversation acts for,
	// resolved by walking causedBy (design D-A, coordinator-owner-reach) —
	// "" for a conversation that is itself a Coordinator's own root (Build
	// reads conv.CoordinatorRef directly for that case) or that acts for
	// no Coordinator at all. See ResolveActingCoordinator's doc comment for
	// why this is a duplicated walk rather than an imported one.
	ActingCoordinator string
}

// ResolveFor picks the execution backend for a CONVERSATION and reports whether
// a named runtime was missing.
//
// ONE resolution rule, in one place: the reconciler builds pods from it and the
// dispatch path asks it whether continuity is possible here, and those two
// answering differently would mean a conversation promised continuity by one
// component and denied it by the other.
//
// IT TAKES THE CONVERSATION, NOT THE PROFILE, because the profile is no longer
// an input to the answer. Leaving one in the signature would leave a caller
// free to pass it and believe it mattered, which is the state this change ended.
// The deprecated profile ref is read INSIDE, off the conversation's own
// profileRef, for the one release it survives.
//
// PRECEDENCE, and no other order — see design D3:
//
//	runtime:  conversation.spec.runtimeRef -> profile.spec.runtimeRef
//	          (DEPRECATED) -> AgentRuntime/default -> bootstrap
//	identity: conversation.spec.serviceAccountName -> runtime.spec.serviceAccountName
//	          -> chart default (which reaches here as the bootstrap config)
//	storage:  conversation.spec.contextClaimName / .workspaceClaimName
//	          -> the release default (bootstrap config) -> ephemeral
//
// THE RUNTIME IS IN NO PART OF THE STORAGE CHAIN. It declares neither volume,
// so an overlay cannot move a conversation's claim, and there is nothing to
// heal from below the snapshot. Empty means ephemeral OR a conversation
// predating the field, and both resolve to the bootstrap default exactly as
// they always did.
//
// THE PIPELINE IS NOT IN EITHER CHAIN AT THIS POINT, and that is the guarantee
// rather than an omission: its fields were RESOLVED into the conversation at
// creation, so nothing reads a Pipeline at dispatch time and editing one cannot
// move a running conversation onto a different identity.
//
//nolint:revive // argument-limit: the public signature of eight callers (reconciler, chat, httpapi, tests), held until the conversations module moves them onto runtimes/contract's ResolveRuntime query
func ResolveFor(ctx context.Context, r client.Reader, store state.Collection[state.ConversationRecord], namespace string,
	conv *state.ConversationRecord, fallback Config) (Resolved, error) {

	name, explicit := runtimeNameFor(ctx, r, namespace, conv)
	own := ownOverrides(ctx, store, conv)
	var rt agentopsv1alpha1.AgentRuntime
	if err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &rt); err != nil {
		if explicit {
			return Resolved{}, fmt.Errorf("runtime %q: %w", name, err) // a named runtime must exist
		}
		return Resolved{Config: own.apply(fallback), ActingCoordinator: own.actingCoordinator}, nil
	}
	// A bad contextSync declaration fails HERE, where the error reaches the
	// Conversation's RuntimeStarted condition. Nothing writes AgentRuntime
	// status, so reporting it on that CR's readiness would mean inventing a
	// reconciler to hold one condition; the CRD schema already rejects the
	// structural errors at admission, and this catches what a schema cannot
	// express — a path that escapes the runtime's home directory.
	if err := rt.Spec.ContextSync.Validate(); err != nil {
		return Resolved{}, fmt.Errorf("runtime %q: %w", name, err)
	}
	return Resolved{
		Config:            own.apply(FromRuntime(&rt.Spec, fallback)),
		ContextStorage:    rt.Spec.ContextStorage,
		ContextSync:       rt.Spec.ContextSync,
		EgressMediation:   rt.Spec.EgressMediation,
		ActingCoordinator: own.actingCoordinator,
	}, nil
}

// overrides is what the conversation's own snapshot lays over whichever backend
// answers.
//
// The snapshotted identity OVERRIDES the runtime's own, and survives the runtime
// being missing entirely: a Pipeline naming an account meant that account,
// whichever backend answers.
//
// The CLAIMS are applied on the same terms and for a stronger reason: nothing
// else can supply them any more, so a missing runtime must not cost a
// conversation the volume it has already written to.
type overrides struct {
	serviceAccount, contextClaim, workspaceClaim string
	// actingCoordinator (design D-A, coordinator-owner-reach) is resolved once,
	// regardless of which backend answers — a MEMBER conversation (no
	// coordinatorRef of its own, like the self-heal reaper) still needs a usable
	// AOPS_MCP_TOKEN, and this is the only place in the pod-build path with a
	// Reader to walk causedBy with. Best-effort: a broken ancestry chain must not
	// fail an otherwise-ordinary pod build over a token this conversation may not
	// even use.
	actingCoordinator string
}

func ownOverrides(ctx context.Context, store state.Collection[state.ConversationRecord],
	conv *state.ConversationRecord) overrides {

	if conv == nil {
		return overrides{}
	}
	return overrides{
		serviceAccount: conv.ServiceAccountName,
		contextClaim:   conv.ContextClaimName, workspaceClaim: conv.WorkspaceClaimName,
		actingCoordinator: resolveActingCoordinatorBestEffort(ctx, store, conv),
	}
}

// apply lays the snapshot over cfg: a non-empty field wins.
func (o overrides) apply(cfg Config) Config {
	if o.contextClaim != "" {
		cfg.ContextPVC = o.contextClaim
	}
	if o.workspaceClaim != "" {
		cfg.WorkspacePVC = o.workspaceClaim
	}
	if o.serviceAccount != "" {
		cfg.ServiceAccount = o.serviceAccount
	}
	return cfg
}

// runtimeNameFor is the runtime a conversation names, and whether it named one
// (a named runtime must exist, the default may be absent).
func runtimeNameFor(ctx context.Context, r client.Reader, namespace string, conv *state.ConversationRecord) (string, bool) {
	if conv == nil {
		return "default", false
	}
	if conv.RuntimeRef != "" {
		return conv.RuntimeRef, true
	}
	// DEPRECATED, one release: a profile applied before the upgrade keeps
	// dispatching to the runtime it named. Read below the conversation's
	// own snapshot — which already carries the Pipeline's choice — so an
	// install that adopts the new model needs no profile edit. Delete this
	// branch with AgentProfileSpec.RuntimeRef.
	if n := deprecatedProfileRuntime(ctx, r, namespace, conv); n != "" {
		return n, true
	}
	return "default", false
}

// deprecatedProfileRuntime reads AgentProfile.spec.runtimeRef off the
// conversation's profile. DELETE WITH THE FIELD — it is the whole of the
// one-release dual read, kept in one named function so its removal is one
// deletion rather than a sweep.
//
// A profile that cannot be read answers "" rather than failing: the caller then
// falls through to `default`, which is what a conversation with no snapshot and
// no readable profile ran on before this branch existed.
func deprecatedProfileRuntime(ctx context.Context, r client.Reader, namespace string,
	conv *state.ConversationRecord) string {

	if conv.ProfileRef == "" {
		return ""
	}
	var profile agentopsv1alpha1.AgentProfile
	if err := r.Get(ctx, types.NamespacedName{
		Namespace: namespace, Name: conv.ProfileRef}, &profile); err != nil {
		return ""
	}
	//nolint:staticcheck // the one-release dual read of the deprecated profile runtimeRef, deleted with the field
	if profile.Spec.RuntimeRef == nil {
		return ""
	}
	return profile.Spec.RuntimeRef.Name //nolint:staticcheck // same dual read
}

// ContinuityPossible reports whether a conversation on this backend can carry
// context between runs at all — the rule is domain.ContinuityPossible, applied
// to what this backend declared.
func (r Resolved) ContinuityPossible() bool {
	return domain.ContinuityPossible(string(r.ContextStorage), r.Config.ContextPVC)
}
