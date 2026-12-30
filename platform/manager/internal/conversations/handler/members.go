// The conversation mechanics a coordinated verb leans on: opening a member,
// closing a conversation with or without its subtree, appending an input
// exactly once, and listing a subtree. They stay with the conversation code
// until the conversations module takes it (manager-modulith section 10); the
// coordination module reaches them only through conversations/contract
// (CreateMember, CloseConversation, AppendInput — coordbridge.go).
//
// The rules that decide WHETHER a member may be opened, closed or escalated —
// the cycle walk, the per-level budgets, the scope of a close — are the
// coordination module's, not here.
package handler

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/domain"

	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	runtimescontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/contract"

	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler/dispatch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler/namewords"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/capspec"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/claimants"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// resolveWorkspaceSharing is `member-workspace-sharing`'s owner resolution
// (design D2), ONE HOP: an entry declaring `workspace: own` (or omitting
// the field, its default) makes the member its own owner — ownClaimName,
// the member's own capability's resolved claim, unchanged, and an empty
// WorkspaceOwnerID ("absent reads as the conversation itself").
//
// An entry declaring `workspace: shared` resolves the owner from the
// CALLER's own already-resolved WorkspaceOwnerID when it carries one,
// falling through to the caller's own ID otherwise. This is what flattens
// a chain of sharing members onto one owner as it is built (a member of a
// sharing member resolves to its parent's owner, never to its parent) —
// the caller's WorkspaceOwnerID is itself never re-resolved, so no walk is
// needed here either.
//
// The returned claim is always read off the OWNER's own record — never
// ownClaimName, which is the member's OWN capability's claim and is
// deliberately not consulted once sharing is declared (D3: shared FORCES
// the owner's claim, equal or not). A resolved owner with no workspace
// claim — an ephemeral per-pod volume, which cannot be shared — refuses the
// invoke naming the entry and the reason: this is D3's second refusal
// point, the Coordinator's own readiness (workspaceLayoutProblem's sibling
// in internal/controller) being the first and catching the common case
// before a slot is ever spent.
func (r *Router) resolveWorkspaceSharing(ctx context.Context, caller *state.ConversationRecord,
	entry *agentopsv1alpha1.CoordinatorAgentEntry) (*state.ConversationRecord, error) {

	ownerID := caller.WorkspaceOwnerID
	if ownerID == "" {
		ownerID = caller.ID
	}
	owner := caller
	if ownerID != caller.ID {
		fetched, err := r.conversationByID(ctx, ownerID)
		if err != nil {
			return nil, fmt.Errorf("agents[%s]: workspace: shared: resolve owner: %w", entry.Name, err)
		}
		owner = fetched
	}
	if owner.WorkspaceClaimName == "" {
		return nil, fmt.Errorf("agents[%s]: workspace: shared requires a workspace claim, none resolves", entry.Name)
	}
	return owner, nil
}

// shareWorkspace points a `workspace: shared` member at its owner's tree: the
// owner's claim and subPath, the entry's own `repos`/`subPath` selector when
// it names one, and, when the member's capability names a `workingDir` but
// no repositories of its own, that directory of the owner's checkout. An
// entry that does not share leaves the member as it resolved.
func (r *Router) shareWorkspace(ctx context.Context, member *state.ConversationRecord, in memberSpec) error {
	if in.entry.Workspace != agentopsv1alpha1.WorkspaceShared {
		return nil
	}
	owner, err := r.resolveWorkspaceSharing(ctx, in.caller, in.entry)
	if err != nil {
		return err
	}
	member.WorkspaceClaimName, member.WorkspaceOwnerID = owner.WorkspaceClaimName, cmp.Or(in.caller.WorkspaceOwnerID, in.caller.ID)

	ownerRepos := repositoryNames(owner.Repositories)
	if err := applyWorkspaceSelector(member, in.entry, ownerRepos); err != nil {
		return err
	}
	return applyOwnerWorkingDir(member, in.entry, in.resolved.capability, ownerRepos)
}

// applyWorkspaceSelector is `shareWorkspace`'s `repos`/`subPath` half: the
// entry's own selector, checked against the owner's repositories, narrowing
// the member's mount (per-repo-scoping).
func applyWorkspaceSelector(member *state.ConversationRecord, entry *agentopsv1alpha1.CoordinatorAgentEntry, ownerRepos []string) error {
	if len(entry.Repos) > 0 {
		if err := kernel.CheckSharedRepos(entry.Repos, ownerRepos); err != nil {
			return fmt.Errorf("agents[%s]: workspace: shared: %w", entry.Name, err)
		}
		member.WorkspaceRepos = entry.Repos
	}
	if entry.SubPath != "" {
		if err := kernel.CheckSharedSubPath(entry.SubPath); err != nil {
			return fmt.Errorf("agents[%s]: workspace: shared: %w", entry.Name, err)
		}
		member.WorkspaceSubPath = entry.SubPath
	}
	return nil
}

// applyOwnerWorkingDir is `shareWorkspace`'s `workingDir` half: a capability
// naming a directory of the owner's checkout, but no repositories of its
// own, resolves that directory against the owner's tree.
func applyOwnerWorkingDir(member *state.ConversationRecord, entry *agentopsv1alpha1.CoordinatorAgentEntry,
	capability agentopsv1alpha1.AgentCapabilitySpec, ownerRepos []string) error {
	if capability.Repositories != nil || capability.WorkingDir == "" {
		return nil
	}
	if err := domain.CheckSharedWorkingDir(capability.WorkingDir, ownerRepos); err != nil {
		return fmt.Errorf("agents[%s]: workspace: shared: %w", entry.Name, err)
	}
	if err := kernel.CheckSharedWorkingDirAgainstRepos(capability.WorkingDir, entry.Repos); err != nil {
		return fmt.Errorf("agents[%s]: workspace: shared: %w", entry.Name, err)
	}
	member.WorkingDir = capability.WorkingDir
	return nil
}

func repositoryNames(repos []state.RepositoryEntry) []string {
	names := make([]string, 0, len(repos))
	for _, r := range repos {
		names = append(names, r.Name)
	}
	return names
}

// createMember opens a new member conversation for one `agents[]` entry,
// resolving its capability whether the entry names an AgentCapability or nests
// another Coordinator — mirroring internal/signalroute's own createConversation
// wiring-snapshot shape, with CausedBy in place of Signal/PipelineRef and no
// channels bound (coordination-loop: "a caused conversation binds no
// channel").
func (r *Router) createMember(ctx context.Context, caller *state.ConversationRecord,
	entry *agentopsv1alpha1.CoordinatorAgentEntry, task, initiationID string) (*state.ConversationRecord, error) {

	resolved, err := r.resolveEntry(ctx, entry)
	if err != nil {
		return nil, err
	}
	snap, err := r.Peers.Snapshot(ctx, resolved.persistenceName, resolved.capability)
	if err != nil {
		return nil, fmt.Errorf("snapshot the execution wiring of member %s: %w", entry.Name, err)
	}
	spec := memberSpec{caller: caller, entry: entry, resolved: resolved, snap: snap, task: task, initiationID: initiationID}
	member := r.memberRecord(ctx, spec)
	// member-workspace-sharing design D2/D3: refused here, at invoke time, when
	// the resolved owner has nothing to share — the second of D3's two refusal
	// points, the Coordinator's own readiness being the first.
	if err := r.shareWorkspace(ctx, member, spec); err != nil {
		return nil, err
	}
	// The word-chain and the actual Create are AllocateName's below —
	// readable-conversation-names: an object name is a deterministic
	// word-chain, never metadata.generateName's random suffix. The word
	// source is the invoked agents[] entry name, non-empty by
	// construction (a CoordinatorAgentEntry always names one).
	if _, err := namewords.AllocateName(ctx, r.Conversations, "member", namewords.Words(entry.Name), member); err != nil {
		return nil, err
	}
	if err := r.appendInputIdempotent(ctx, member.Name, state.InputItem{
		ID: newInputID(), Type: state.InputTask, Payload: task, ReceivedAt: time.Now(),
		Origin: &state.InputOrigin{Kind: state.OriginMember, Name: caller.Name, Entry: entry.Name},
	}); err != nil {
		return nil, err
	}
	r.Activity.Emit(activity.Event{
		Kind:         activity.KindConversationCreated,
		From:         activity.Node(activity.NodeConversation, caller.Name),
		To:           activity.Node(activity.NodeConversation, member.Name),
		Conversation: member.Name,
		Detail:       "invoked as " + entry.Name,
	})
	return member, nil
}

// resolvedEntry is what an `agents[]` entry resolves to: the capability the
// member runs under, the name its persistence claims derive from and, when the
// entry nests a Coordinator, that Coordinator.
type resolvedEntry struct {
	capability      agentopsv1alpha1.AgentCapabilitySpec
	persistenceName string
	nested          *agentopsv1alpha1.Coordinator
}

// resolveEntry resolves an entry's capability whether it names an
// AgentCapability or nests another Coordinator.
func (r *Router) resolveEntry(ctx context.Context, entry *agentopsv1alpha1.CoordinatorAgentEntry) (resolvedEntry, error) {
	switch {
	case entry.CapabilityRef != nil:
		var ac agentopsv1alpha1.AgentCapability
		if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: entry.CapabilityRef.Name}, &ac); err != nil {
			return resolvedEntry{}, fmt.Errorf("agentcapability/%s: %w", entry.CapabilityRef.Name, err)
		}
		return resolvedEntry{capability: ac.Spec, persistenceName: entry.CapabilityRef.Name}, nil
	case entry.CoordinatorRef != nil:
		var n agentopsv1alpha1.Coordinator
		if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: entry.CoordinatorRef.Name}, &n); err != nil {
			return resolvedEntry{}, fmt.Errorf("coordinator/%s: %w", entry.CoordinatorRef.Name, err)
		}
		capability, err := capspec.ResolveCapability(ctx, r.Reader, claimants.CoordinatorClaimant(&n))
		if err != nil {
			return resolvedEntry{}, fmt.Errorf("coordinator/%s: resolve capability: %w", entry.CoordinatorRef.Name, err)
		}
		return resolvedEntry{capability: capability, persistenceName: entry.CoordinatorRef.Name, nested: &n}, nil
	default:
		return resolvedEntry{}, fmt.Errorf("agents[%s] names neither capabilityRef nor coordinatorRef", entry.Name)
	}
}

// memberSpec is everything a new member's record is built from.
type memberSpec struct {
	caller       *state.ConversationRecord
	entry        *agentopsv1alpha1.CoordinatorAgentEntry
	resolved     resolvedEntry
	snap         runtimescontract.ExecutionSnapshot
	task         string
	initiationID string
}

// memberRecord is the snapshot a new member is created from, before its
// workspace sharing is decided.
func (r *Router) memberRecord(ctx context.Context, in memberSpec) *state.ConversationRecord {
	caller, entry, resolved, snap := in.caller, in.entry, in.resolved, in.snap
	capability := resolved.capability
	// Resolved and snapshotted once, like every other field SnapshotFor
	// returns (multi-repo-workspace design D2): a member's workspace
	// layout is fixed at its own creation, never re-read at its next pod
	// build.
	repos := capspec.ResolveRepositories(ctx, r.Reader, r.Namespaces.Control, capability)
	member := &state.ConversationRecord{
		ProfileRef:         capability.ProfileName(),
		Toolsets:           capspec.ToolsetBindingOf(capability.Toolsets),
		MCPConfigs:         capspec.ToolingBindingOf(capability.MCPConfigs),
		RuntimeRef:         snap.RuntimeRef,
		ServiceAccountName: snap.ServiceAccountName,
		ContextClaimName:   snap.ContextClaim,
		RepoContext:        entry.RepoContext,
		WorkspaceClaimName: snap.WorkspaceClaim,
		Repositories:       capspec.RepositoriesOf(repos.Repositories),
		AgentFile:          capspec.AgentFileOf(repos.AgentFile),
		WorkingDir:         repos.WorkingDir,
		CausedBy:           &state.Provenance{Parent: caller.ID, Entry: entry.Name},
		Title:              memberTitle(entry.Name, in.task),
		CorrelationID:      in.initiationID,
	}
	// The per-task turn ceiling rides the member, snapshotted like every other
	// limit: editing the Coordinator later never reaches it. The member's own
	// capability may set one too, and the lower of the two wins.
	member.TurnLimit = capability.MaxTurnsPerRun
	if caller.Budget != nil {
		member.TurnLimit = dispatch.LowerLimit(member.TurnLimit, caller.Budget.MaxMemberTurns)
	}
	if resolved.nested != nil {
		member.CoordinatorRef = entry.CoordinatorRef.Name
		claimant := claimants.CoordinatorClaimant(resolved.nested)
		member.EscalationChannelRefs = claimant.EscalationChannelRefs()
		// The member's own resource ceiling is status, which a record carries
		// beside the spec, so it rides the one Create.
		member.Budget = claimant.SnapshotBudget()
	}
	return member
}

// AppendMemberResult routes one member's result onto its immediate PARENT,
// one hop, never the tree's ultimate root (coordination-loop). dedupID is the
// caller's idempotency key (e.g. "member:<conversation>:<runId>") — a repeat
// append with the SAME id while it is still pending is a no-op; the durable
// per-run marker is the caller's job (RunStatus.RoutedToParent), since once
// this input is processed and pruned there is nothing left here to compare
// against.
// member's own ID is checked against causedBy.Parent to guard the provenance
// invariant ("never feed a conversation its own output") — its display Name is
// carried into the input's Origin for a person reading the parent's thread
// (chat.delivery.go renders it verbatim).
func (r *Router) AppendMemberResult(ctx context.Context, member *state.ConversationRecord, dedupID, result string) error {
	causedBy := member.CausedBy
	if causedBy == nil || causedBy.Parent == member.ID {
		return nil // no parent, or a provenance bug — never feed a conversation its own output
	}
	item := state.InputItem{
		ID: dedupID, Type: state.InputTask, Payload: result, ReceivedAt: time.Now(),
		Origin: &state.InputOrigin{Kind: state.OriginMember, Name: member.Name, Entry: causedBy.Entry},
	}
	return r.appendInputIdempotentByID(ctx, causedBy.Parent, item)
}

// appendInputIdempotentByID resolves parentID (CausedBy.Parent, the ID) to
// its current Name — the store key, unchanged — before delegating to
// appendInputIdempotent. A parent that no longer exists under any Name is a
// no-op: the reconciler backstop re-derives a missed append, same as any
// other failed delivery.
func (r *Router) appendInputIdempotentByID(ctx context.Context, parentID string, item state.InputItem) error {
	parent, err := r.conversationByID(ctx, parentID)
	if err != nil {
		return state.IgnoreNotFound(err)
	}
	return r.appendInputIdempotent(ctx, parent.Name, item)
}

// appendInputIdempotent submits one input to a NAMED conversation (not
// necessarily the caller's own object), skipping conversations already Closed
// (coordination-loop: "a closed parent receives nothing"). The input id is the
// command id, so a repeat of one still waiting, or consumed inside the queue's
// dedup window, leaves one input.
func (r *Router) appendInputIdempotent(ctx context.Context, convName string, item state.InputItem) error {
	rec, _, err := r.Conversations.Get(ctx, state.Key(convName))
	if err != nil {
		return state.IgnoreNotFound(err)
	}
	if rec.Phase == state.PhaseClosed {
		return nil
	}
	return r.Inputs.Submit(ctx, convName, item.ID, item, nil)
}

// closeWithCascade closes a conversation and every LIVE conversation it
// caused, same reason verbatim, CHILDREN FIRST (conversation-close, design
// D-H): the `causedBy` subtree is walked recursively — a member's own members
// before that member, since a member may itself be a root — and the
// conversation itself closes LAST.
//
// Children go first because the walk can fail part-way. Returning on the
// first failure then leaves an OPEN, still-reachable ancestor over a partly
// closed subtree, and a repeated close resumes from the members still open.
// The old order — ancestor first — left a closed root over open members that
// nothing could reach any more.
func (r *Router) closeWithCascade(ctx context.Context, conv *state.ConversationRecord, reason string) error {
	if err := r.cascadeCloseMembers(ctx, conv.ID, reason); err != nil {
		return err
	}
	if err := r.closeConversationReason(ctx, conv, reason); err != nil {
		return err
	}
	// A run on the still-open ancestor may have invoked a member after the walk
	// listed. A closed conversation can invoke nothing more, so this second
	// sweep is the last word and finds only stragglers.
	return r.cascadeCloseMembers(ctx, conv.ID, reason)
}

// cascadeCloseMembers closes every LIVE direct member of parentID, same
// reason verbatim, each recursively closing its own members before itself.
// Returns on the first failure, before any later sibling and before the
// parent — see closeWithCascade for why. An already-Closed member keeps its
// own reason and is skipped. parentID is the parent's ID, matching what
// CausedBy.Parent now holds.
func (r *Router) cascadeCloseMembers(ctx context.Context, parentID, reason string) error {
	list, err := r.Conversations.List(ctx, state.ByCausedBy, parentID)
	if err != nil {
		return err
	}
	for i := range list {
		member := &list[i]
		if member.Phase == state.PhaseClosed {
			continue
		}
		if member.CausedBy == nil || member.CausedBy.Parent != parentID {
			continue // the index is a hint; the field is the fact
		}
		if err := r.closeWithCascade(ctx, member, reason); err != nil {
			return err
		}
	}
	return nil
}

// CloseConversationReason closes EXACTLY ONE conversation — no cascade —
// idempotent on an already-Closed target. Exported for the command-bus
// close cascade's own accept-time decomposition (async-command-bus design
// D-7, internal/conversationtask.CloseMemberRequests): a cascade's member tasks
// close only themselves through this method, never closeWithCascade/
// cascadeCloseMembers — the recursion those two perform now happens once,
// at accept time, as the ordered task list itself, rather than inside any
// one task.
func (r *Router) CloseConversationReason(ctx context.Context, conv *state.ConversationRecord, reason string) error {
	return r.closeConversationReason(ctx, conv, reason)
}

// closeConversationReason is closeConversation plus a stamped CloseReason —
// required from a coordinator's own close (conversation-close), absent from
// an ordinary `/close`.
func (r *Router) closeConversationReason(ctx context.Context, conv *state.ConversationRecord, reason string) error {
	if conv.Phase == state.PhaseClosed {
		return nil
	}
	farewell := fmt.Sprintf("👋 Conversation closed (%s). This thread is archived — reply here "+
		"and I will start a fresh conversation, or reopen this one from the console to continue "+
		"with its history.", reason)
	r.eachBoundThread(ctx, conv, "", func(ch *agentopsv1alpha1.Channel, tid *string) {
		r.Ops.EnqueueFarewell(ctx, ch, conv, tid, channelscontract.Notice(farewell))
	})
	now := time.Now()
	return state.IgnoreNotFound(state.Patch(ctx, r.Conversations, conv, func(rec *state.ConversationRecord) {
		rec.Phase = state.PhaseClosed
		rec.ClosedAt = &now
		rec.CloseReason = domain.Bounded(reason, agentopsv1alpha1.MaxCloseReason)
	}))
}

// memberTitle names a member conversation from the entry it was invoked as,
// plus the task's own words when there are any.
//
// NOT cut to Telegram's own topic-name shape here — length limits belong to
// the component that knows them (gotchas.md / invariants.md: "a manager-side
// fix would be one transport's limits imposed on all of them"). Telegram
// already enforces its own 128-character topic-name cap
// (`channels/telegram/telegram.go`, `telegramTopicLimit`); a 60-rune cut HERE
// was Telegram's constraint leaking into every other channel and the
// console's own list/chat views, cutting an alert's title mid-word for
// readers who never touch Telegram.
//
// Still bounded, by agentopsv1alpha1.MaxConversationTitle — a different
// bound for a different reason (see that constant's own comment):
// ConversationSpec.Title is an etcd-permanent field set from a task's own
// words, which has nothing to do with any one transport's render shape.
func memberTitle(entryName, task string) string {
	fields := strings.Fields(task)
	if len(fields) == 0 {
		return agentopsv1alpha1.BoundConversationTitle("🤝 " + entryName)
	}
	return agentopsv1alpha1.BoundConversationTitle("🤝 " + entryName + ": " + strings.Join(fields, " "))
}

// Descendants lists every conversation in rootID's own subtree, at any depth,
// downward only (state.Descendants, which the coordination module's `get_tree`
// reads through too). rootID is the root's ID, not its Name
// (conversation-identity Decision 6).
func (r *Router) Descendants(ctx context.Context, rootID string) ([]state.ConversationRecord, error) {
	return state.Descendants(ctx, r.Conversations, rootID)
}

// conversationByID resolves a conversation by its own backend-minted ID
// (state.ByID), never by Get-by-name — the one lookup every stored
// cross-reference (causedBy.Parent) resolves through. state.ErrNotFound
// when no live record carries id.
func (r *Router) conversationByID(ctx context.Context, id string) (*state.ConversationRecord, error) {
	return state.ConversationByID(ctx, r.Conversations, id)
}
