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
package chat

import (
	"context"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/dispatch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namewords"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/runtimepod"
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
	entry *agentopsv1alpha1.CoordinatorAgentEntry, ownClaimName string) (claimName, ownerID string, err error) {

	if entry.Workspace != agentopsv1alpha1.WorkspaceShared {
		return ownClaimName, "", nil
	}
	ownerID = caller.WorkspaceOwnerID
	if ownerID == "" {
		ownerID = caller.ID
	}
	owner := caller
	if ownerID != caller.ID {
		fetched, err := r.conversationByID(ctx, ownerID)
		if err != nil {
			return "", "", fmt.Errorf("agents[%s]: workspace: shared: resolve owner: %w", entry.Name, err)
		}
		owner = fetched
	}
	if owner.WorkspaceClaimName == "" {
		return "", "", fmt.Errorf("agents[%s]: workspace: shared requires a workspace claim, none resolves", entry.Name)
	}
	return owner.WorkspaceClaimName, ownerID, nil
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
	snap := runtimepod.SnapshotFor(ctx, r.Reader, r.Namespaces.Control, resolved.persistenceName, resolved.capability, r.Runtime)
	// member-workspace-sharing design D2/D3: an entry's own `workspace:
	// shared` overrides snap.WorkspaceClaimName above with the OWNER's
	// claim and subPath, never the member's own capability's. Refused here,
	// at invoke time, when the resolved owner has no claim to share — the
	// second of D3's two refusal points, the Coordinator's own readiness
	// being the first.
	workspaceClaimName, workspaceOwnerID, err := r.resolveWorkspaceSharing(ctx, caller, entry, snap.WorkspaceClaimName)
	if err != nil {
		return nil, err
	}
	member := r.memberRecord(ctx, memberSpec{caller: caller, entry: entry, resolved: resolved, snap: snap, task: task, initiationID: initiationID})
	member.WorkspaceClaimName, member.WorkspaceOwnerID = workspaceClaimName, workspaceOwnerID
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
		capability, err := dispatch.ResolveCapability(ctx, r.Reader, coordinatorClaimant{&n})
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
	snap         runtimepod.Snapshot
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
	repos := dispatch.ResolveRepositories(ctx, r.Reader, r.Namespaces.Control, capability)
	member := &state.ConversationRecord{
		ProfileRef:         capability.ProfileName(),
		Toolsets:           dispatch.ToolsetBindingOf(capability.Toolsets),
		MCPConfigs:         dispatch.ToolingBindingOf(capability.MCPConfigs),
		RuntimeRef:         snap.RuntimeRef,
		ServiceAccountName: snap.ServiceAccountName,
		ContextClaimName:   snap.ContextClaimName,
		RepoContext:        entry.RepoContext,
		Repositories:       dispatch.RepositoriesOf(repos.Repositories),
		AgentFile:          dispatch.AgentFileOf(repos.AgentFile),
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
		claimant := coordinatorClaimant{resolved.nested}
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

// appendInputIdempotent appends one input to a NAMED conversation (not
// necessarily the caller's own object), skipping conversations already
// Closed (coordination-loop: "a closed parent receives nothing") and skipping
// a repeat of an id already pending, with optimistic retry on conflict.
func (r *Router) appendInputIdempotent(ctx context.Context, convName string, item state.InputItem) error {
	if r.Inputs != nil {
		return r.submitInputIdempotent(ctx, convName, item)
	}
	_, err := state.Mutate(ctx, r.Conversations, state.Key(convName), func(rec *state.ConversationRecord) error {
		if rec.Phase == state.PhaseClosed {
			return nil
		}
		for i := range rec.Inputs {
			if rec.Inputs[i].ID == item.ID {
				return nil
			}
		}
		rec.Inputs = append(rec.Inputs, item)
		return nil
	})
	return state.IgnoreNotFound(err)
}

// submitInputIdempotent is appendInputIdempotent over the input queue: the input
// id is the command id, so a repeat of one still waiting, or consumed inside the
// queue's dedup window, leaves one input.
func (r *Router) submitInputIdempotent(ctx context.Context, convName string, item state.InputItem) error {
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
		r.Ops.EnqueueFarewell(ctx, ch, conv, tid, channelsdomain.Notice(farewell))
	})
	now := time.Now()
	return state.IgnoreNotFound(state.Patch(ctx, r.Conversations, conv, func(rec *state.ConversationRecord) {
		rec.Phase = state.PhaseClosed
		rec.ClosedAt = &now
		rec.CloseReason = boundedString(reason, agentopsv1alpha1.MaxCloseReason)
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

func boundedString(s string, limit int) string {
	if len(s) > limit {
		return s[:limit]
	}
	return s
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
