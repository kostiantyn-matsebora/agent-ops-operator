package handler

import (
	"context"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/capspec"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// notReadySuffix and coordinatorRefLabel are the recurring fragments of a
// problem string, named once so they read the same everywhere they appear.
const (
	notReadySuffix      = " not ready"
	coordinatorRefLabel = ": coordinator/"
)

// WorkspaceClaimResolver is the workspace claim a route's persistence resolves to
// against the release defaults — a rule the runtimes side owns.
type WorkspaceClaimResolver func(pipeline string, persistence *agentopsv1alpha1.PipelinePersistence) string

// WorkspaceLayoutCheck reports the FIRST workspace-layout cause a resolved
// capability holds, or bad=false when none applies. The rule belongs to the
// runtimes side; the coordination module is handed it, never imports it.
type WorkspaceLayoutCheck func(ctx context.Context, c client.Reader, namespace string,
	spec agentopsv1alpha1.AgentCapabilitySpec) (reason, message string, bad bool)

// CapabilityRefsCheck names the references a capability spec holds that do not
// resolve — the wiring module's own rule, so a capability is validated by one
// rule whoever holds it. The module is handed it, never imports it.
type CapabilityRefsCheck func(ctx context.Context, c client.Reader, namespace string,
	spec agentopsv1alpha1.AgentCapabilitySpec) []string

// Coordinators validates one Coordinator's wiring: its own capability, the
// sources and channels it names, and every `agents[]` entry — through the SAME
// capability-refs rule a Pipeline and an AgentCapability already use, so a
// capability is never validated by a third rule.
//
// It creates nothing and originates no conversation: a Coordinator nobody
// applies, or that nothing yet reads, changes nothing.
type Coordinators struct {
	Client client.Client
	// WorkspaceClaim answers which workspace claim the Coordinator's own root
	// resolves to — the same question SnapshotFor resolves a member's claim
	// against, answered by the runtimes side so the release default stays its
	// own. A `shared` entry needs that claim to be non-empty.
	WorkspaceClaim WorkspaceClaimResolver
	// IconSync fetches spec.icon (promoted from the inline AgentCapabilitySpec,
	// exactly as on Pipeline) when it names something to fetch. Nil in a test
	// building this handler without one.
	IconSync *iconsync.Syncer
	// WorkspaceLayout is the workspace-layout rule, checked once every ref
	// resolved.
	WorkspaceLayout WorkspaceLayoutCheck
	// CapabilityRefs is the wiring module's capability-refs rule.
	CapabilityRefs CapabilityRefsCheck
}

// Reconcile validates one Coordinator. It is a pure command handler: its I/O
// uses context.Background() because a pure handler has no ctx to propagate.
func (h *Coordinators) Reconcile(c contract.ReconcileCoordinator) (contract.ReconcileResult, error) {
	ctx := context.Background()
	var co agentopsv1alpha1.Coordinator
	if err := h.Client.Get(ctx, types.NamespacedName{Namespace: c.Namespace, Name: c.Name}, &co); err != nil {
		if apierrors.IsNotFound(err) {
			return contract.ReconcileResult{}, nil // gone between the event and the reconcile
		}
		return contract.ReconcileResult{}, fmt.Errorf("read coordinator %s/%s: %w", c.Namespace, c.Name, err)
	}

	missing := h.problems(ctx, h.Client, &co, domain.NewPath(co.Name))

	// A name held by both a Coordinator and a Pipeline is reported HERE, on the
	// Coordinator — addressing (`/<name>`) cannot tell the two apart, and this is
	// the object whose own Ready this rule was written against. The Pipeline's
	// own Ready is untouched.
	var p agentopsv1alpha1.Pipeline
	if err := h.Client.Get(ctx, types.NamespacedName{Namespace: co.Namespace, Name: co.Name}, &p); err == nil {
		missing = append(missing, "pipeline/"+co.Name+" holds the same name")
	}

	patch := client.MergeFrom(co.DeepCopy())
	apimeta.SetStatusCondition(&co.Status.Conditions, h.ready(ctx, &co, missing))
	iconsync.Apply(&co.Status.Conditions, h.IconSync.Sync(ctx, co.Spec.Icon))
	if err := h.Client.Status().Patch(ctx, &co, patch); err != nil {
		return contract.ReconcileResult{}, fmt.Errorf("patch coordinator %s/%s status: %w", co.Namespace, co.Name, err)
	}
	return contract.ReconcileResult{}, nil
}

// ready is the Ready verdict: the dangling references first, and only when none
// dangles, the workspace layout of the resolved capability.
func (h *Coordinators) ready(ctx context.Context, co *agentopsv1alpha1.Coordinator, missing []string) metav1.Condition {
	ready := metav1.Condition{Type: "Ready", Status: metav1.ConditionTrue, Reason: "WiringValid"}
	if len(missing) > 0 {
		ready.Status = metav1.ConditionFalse
		ready.Reason = "MissingReferences"
		ready.Message = "unresolved references: " + strings.Join(missing, ", ")
		return ready
	}
	// capspec.ResolveCapability rather than the manual AgentRef-or-inline branch
	// a Pipeline runs: problems above already proved every ref on this
	// Coordinator's OWN capability resolves, so re-resolving it here the same way
	// every other reader of a capability does is exactly ResolveCapability's
	// purpose, not a second rule for the same fact.
	resolved, err := capspec.ResolveCapability(ctx, h.Client, co)
	if err != nil {
		return ready
	}
	if reason, message, bad := h.WorkspaceLayout(ctx, h.Client, co.Namespace, resolved); bad {
		ready.Status = metav1.ConditionFalse
		ready.Reason = reason
		ready.Message = message
	}
	return ready
}

// problems computes the reachable-Ready problems for one Coordinator. It is used
// both for the object's own reconcile and, nested, to decide whether the
// Coordinator behind an `agents[]` `coordinatorRef` entry is itself Ready —
// through this same function, so a directly reconciled Coordinator and one only
// reached through nesting are validated identically.
//
// path carries the set of Coordinator names already on the current path. A
// `coordinatorRef` naming one already in it is a STATIC cycle: it is reported as
// a problem rather than recursed into again. This is the static counterpart to
// the live, causedBy-walking cycle guard `invoke` runs.
func (h *Coordinators) problems(ctx context.Context, c client.Reader, co *agentopsv1alpha1.Coordinator, path domain.Path) []string {
	missing := h.capabilityProblems(ctx, c, co)
	for _, ref := range co.Spec.SignalSourceRefs {
		var src agentopsv1alpha1.SignalSource
		if err := c.Get(ctx, types.NamespacedName{Namespace: co.Namespace, Name: ref.Name}, &src); err != nil {
			missing = append(missing, "signalsource/"+ref.Name)
		}
	}
	for _, ref := range co.Spec.ChannelRefs {
		var ch agentopsv1alpha1.Channel
		if err := c.Get(ctx, types.NamespacedName{Namespace: co.Namespace, Name: ref.Name}, &ch); err != nil {
			missing = append(missing, "channel/"+ref.Name)
		}
	}

	// member-workspace-sharing design D3: checked against THIS Coordinator's own
	// root, so a nested Coordinator's `shared` entries are judged against its OWN
	// resolved claim, never the Coordinator that invokes it — the recursive call
	// below runs this same check again for the nested object.
	missing = append(missing, h.sharedWorkspaceProblems(ctx, c, co)...)
	missing = append(missing, h.scopedWorkspaceProblems(ctx, c, co)...)

	for _, entry := range co.Spec.Agents {
		missing = append(missing, h.entryProblems(ctx, c, co.Namespace, entry, path)...)
	}
	return missing
}

// capabilityProblems validates the Coordinator's OWN capability: a dangling
// capabilityRef, neither a capabilityRef nor a profileRef, or — inline — the
// same refs an AgentCapability validates on itself.
func (h *Coordinators) capabilityProblems(ctx context.Context, c client.Reader, co *agentopsv1alpha1.Coordinator) []string {
	switch {
	case co.Spec.AgentRef != nil:
		var capability agentopsv1alpha1.AgentCapability
		if err := c.Get(ctx, types.NamespacedName{Namespace: co.Namespace, Name: co.Spec.AgentRef.Name}, &capability); err != nil {
			return []string{"agentcapability/" + co.Spec.AgentRef.Name}
		}
		if !apimeta.IsStatusConditionTrue(capability.Status.Conditions, "Ready") {
			return []string{"agentcapability/" + co.Spec.AgentRef.Name + notReadySuffix}
		}
		return nil
	case co.Spec.ProfileRef == nil:
		return []string{"profileRef or capabilityRef"}
	default:
		return h.CapabilityRefs(ctx, c, co.Namespace, co.Spec.AgentCapabilitySpec)
	}
}

// sharedWorkspaceProblems is `member-workspace-sharing`'s readiness refusal: an
// entry declaring `workspace: shared` needs co's OWN root to resolve a workspace
// claim, because an ephemeral per-pod volume cannot be shared. Reports one
// problem per such entry, naming it, rather than one problem for the whole
// object — matching entryProblems' own per-entry granularity.
//
// A capability that does not itself resolve is left alone here: the
// capability-ref section already names that failure under "MissingReferences",
// and restating it as a missing workspace claim would be a second rule for the
// same fact.
func (h *Coordinators) sharedWorkspaceProblems(ctx context.Context, c client.Reader, co *agentopsv1alpha1.Coordinator) []string {
	var sharedEntries []string
	for _, entry := range co.Spec.Agents {
		if entry.Workspace == agentopsv1alpha1.WorkspaceShared {
			sharedEntries = append(sharedEntries, entry.Name)
		}
	}
	if len(sharedEntries) == 0 {
		return nil
	}
	resolvedCapability, err := capspec.ResolveCapability(ctx, c, co)
	if err != nil {
		return nil
	}
	if h.WorkspaceClaim(co.Name, resolvedCapability.Persistence) != "" {
		return nil
	}
	problems := make([]string, 0, len(sharedEntries))
	for _, name := range sharedEntries {
		problems = append(problems, fmt.Sprintf(
			"agents[%s]: workspace: shared requires a workspace claim, none resolves", name))
	}
	return problems
}

// scopedWorkspaceProblems is per-repo-scoping's own readiness refusal: an
// entry's `repos`/`subPath` selector is judged against THIS Coordinator's
// own resolved repository list — the same "own root" simplification
// sharedWorkspaceProblems already makes, since the live owner a nested
// chain resolves to at invoke time is not knowable here. The mutual
// exclusivity of `repos` and `subPath`, and their requiring
// `workspace: shared`, are CEL on the CRD and never reached here.
// `subPath` being relative and `..`-free is checked HERE instead of by
// CEL: a per-item string rule on an unbounded `agents[]` exceeds the API
// server's CEL cost budget.
func (h *Coordinators) scopedWorkspaceProblems(ctx context.Context, c client.Reader, co *agentopsv1alpha1.Coordinator) []string {
	var entries []agentopsv1alpha1.CoordinatorAgentEntry
	for _, entry := range co.Spec.Agents {
		if entry.Workspace == agentopsv1alpha1.WorkspaceShared && (len(entry.Repos) > 0 || entry.SubPath != "") {
			entries = append(entries, entry)
		}
	}
	if len(entries) == 0 {
		return nil
	}
	resolvedCapability, err := capspec.ResolveCapability(ctx, c, co)
	if err != nil {
		return nil
	}
	resolved := capspec.ResolveRepositories(ctx, c, co.Namespace, resolvedCapability)
	ownerRepos := make([]string, 0, len(resolved.Repositories))
	for _, repo := range resolved.Repositories {
		ownerRepos = append(ownerRepos, repo.Name)
	}
	var problems []string
	for _, entry := range entries {
		problems = append(problems, h.scopedWorkspaceEntryProblems(ctx, c, co.Namespace, entry, ownerRepos)...)
	}
	return problems
}

// scopedWorkspaceEntryProblems checks one entry's `repos`/`subPath`
// selector against the owner's resolved list and its own shape, then —
// when the entry also names a capabilityRef — that the member's OWN
// resolved `workingDir` stays inside a `repos` selection, naming the entry
// either way.
func (h *Coordinators) scopedWorkspaceEntryProblems(ctx context.Context, c client.Reader, namespace string,
	entry agentopsv1alpha1.CoordinatorAgentEntry, ownerRepos []string) []string {

	label := "agents[" + entry.Name + "]"
	if len(entry.Repos) > 0 {
		if err := kernel.CheckSharedRepos(entry.Repos, ownerRepos); err != nil {
			return []string{fmt.Sprintf("%s: %s", label, err)}
		}
	}
	if err := kernel.CheckSharedSubPath(entry.SubPath); err != nil {
		return []string{fmt.Sprintf("%s: %s", label, err)}
	}
	if entry.CapabilityRef == nil {
		return nil
	}
	var capability agentopsv1alpha1.AgentCapability
	if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: entry.CapabilityRef.Name}, &capability); err != nil {
		return nil // reported under MissingReferences already
	}
	if err := kernel.CheckSharedWorkingDirAgainstRepos(capability.Spec.WorkingDir, entry.Repos); err != nil {
		return []string{fmt.Sprintf("%s: %s", label, err)}
	}
	return nil
}

// entryProblems validates one `agents[]` entry: its ref exists, and what it names
// is itself Ready. A `coordinatorRef` recurses through problems, carrying the
// path forward.
func (h *Coordinators) entryProblems(ctx context.Context, c client.Reader, namespace string,
	entry agentopsv1alpha1.CoordinatorAgentEntry, path domain.Path) []string {

	label := "agents[" + entry.Name + "]"
	switch {
	case entry.CapabilityRef != nil:
		var capability agentopsv1alpha1.AgentCapability
		if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: entry.CapabilityRef.Name}, &capability); err != nil {
			return []string{label + ": agentcapability/" + entry.CapabilityRef.Name}
		}
		if !apimeta.IsStatusConditionTrue(capability.Status.Conditions, "Ready") {
			return []string{label + ": agentcapability/" + entry.CapabilityRef.Name + notReadySuffix}
		}
		return nil
	case entry.CoordinatorRef != nil:
		name := entry.CoordinatorRef.Name
		if path.Contains(name) {
			return []string{label + coordinatorRefLabel + name + " cycle"}
		}
		var nested agentopsv1alpha1.Coordinator
		if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &nested); err != nil {
			return []string{label + coordinatorRefLabel + name}
		}
		if len(h.problems(ctx, c, &nested, path.With(name))) > 0 {
			return []string{label + coordinatorRefLabel + name + notReadySuffix}
		}
		return nil
	default:
		// CEL already refuses an entry naming neither ref at admission; this is
		// unreachable against the API server and kept only for a fixture or a fake
		// client that skips validation.
		return []string{label + ": capabilityRef or coordinatorRef"}
	}
}
