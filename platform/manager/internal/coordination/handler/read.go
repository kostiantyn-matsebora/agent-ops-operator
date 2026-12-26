package handler

import (
	"context"
	"errors"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// The reads are pure queries: the caller was authenticated before the query was
// built, each handler reads the bounded projection its reach allows and nothing
// reaches into auth. A refusal is a coded cqrs.Error, classified once.

// Read projects the one conversation a conversation reach names, or every
// conversation a channel reach threads.
func (v *Verbs) Read(q contract.ReadQuery) (contract.Read, error) {
	ctx := context.Background()
	if q.Channel != "" {
		return v.channelProjection(ctx, q.Channel)
	}
	caller, err := v.callerOf(ctx, q.Caller)
	if err != nil {
		return contract.Read{}, err
	}
	target, err := v.resolveReadTarget(ctx, caller, q.Target)
	if err != nil {
		return contract.Read{}, err
	}
	p := projectionOf(target)
	return contract.Read{Conversation: &p}, nil
}

// channelProjection lists the projection of every conversation with a thread on
// the reader's channel.
func (v *Verbs) channelProjection(ctx context.Context, channel string) (contract.Read, error) {
	all, err := v.Conversations.List(ctx, state.ByAll, "")
	if err != nil {
		return contract.Read{}, refuse(err)
	}
	out := []contract.Projection{}
	for i := range all {
		c := &all[i]
		if c.ThreadFor(channel) != nil {
			out = append(out, projectionOf(c))
		}
	}
	return contract.Read{Conversations: out}, nil
}

// ListAgents reads the caller Coordinator's agent entries: name and
// description, and nothing else.
func (v *Verbs) ListAgents(q contract.ListAgents) (contract.Agents, error) {
	ctx := context.Background()
	caller, err := v.callerOf(ctx, q.Caller)
	if err != nil {
		return contract.Agents{}, err
	}
	entries, err := v.coordinatorAgents(ctx, caller)
	if err != nil {
		return contract.Agents{}, refuse(err)
	}
	out := make([]contract.AgentEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, contract.AgentEntry{Name: e.Name, Description: e.Description})
	}
	return contract.Agents{Agents: out}, nil
}

// coordinatorAgents is the calling conversation's own Coordinator's `agents[]`
// entries. The caller must itself be a Coordinator's own conversation, exactly as
// invoke requires — listing agents is a capability of the coordinating agent's
// own conversation.
func (v *Verbs) coordinatorAgents(ctx context.Context, caller *state.ConversationRecord) ([]agentopsv1alpha1.CoordinatorAgentEntry, error) {
	if caller.CoordinatorRef == "" {
		return nil, contract.ErrNotCoordinatorRoot
	}
	co, err := v.coordinator(ctx, caller.CoordinatorRef)
	if err != nil {
		return nil, err
	}
	return co.Spec.Agents, nil
}

// Tree reads the caller's subtree rooted at the resolved target.
func (v *Verbs) Tree(q contract.ReadTree) (*contract.TreeNode, error) {
	ctx := context.Background()
	caller, err := v.callerOf(ctx, q.Caller)
	if err != nil {
		return nil, err
	}
	target, err := v.resolveTreeTarget(ctx, caller, q.Target)
	if err != nil {
		return nil, err
	}
	descendants, err := state.Descendants(ctx, v.Conversations, target.ID)
	if err != nil {
		return nil, refuse(err)
	}
	nodes := make([]domain.Node, 0, len(descendants))
	for i := range descendants {
		d := &descendants[i]
		nodes = append(nodes, domain.Node{ID: d.ID, ParentID: d.CausedBy.Parent, Projection: projectionOf(d)})
	}
	return domain.BuildTree(domain.Node{ID: target.ID, Projection: projectionOf(target)}, nodes), nil
}

// OpenRoots reads the open roots of the Coordinator the caller acts for.
func (v *Verbs) OpenRoots(q contract.ListOpenRoots) (contract.OpenRoots, error) {
	ctx := context.Background()
	caller, err := v.callerOf(ctx, q.Caller)
	if err != nil {
		return contract.OpenRoots{}, err
	}
	roots, err := v.openRoots(ctx, caller)
	if err != nil {
		return contract.OpenRoots{}, refuse(err)
	}
	return contract.OpenRoots{Roots: roots}, nil
}

// openRoots lists every OPEN, UNCAUSED conversation whose coordinatorRef names
// the SAME Coordinator the caller acts for — never a member (whatever
// Coordinator it carries), never a different Coordinator's root, and never the
// caller's own root, since closing it would cascade to close the caller's own
// conversation mid-run.
//
// ALSO EXCLUDED: an Idle root with NO members. The reaper's whole method is
// "re-check each one through the agent that originally handled it" — a root that
// finished its last run and never produced a single member never had an agent to
// re-check through, so there is nothing here that re-checking could ever find
// changed. Left in, a root whose first run failed before it could invoke anyone
// surfaces forever, identically, every cycle, restating one old error with zero
// new information.
func (v *Verbs) openRoots(ctx context.Context, caller *state.ConversationRecord) ([]contract.OpenRoot, error) {
	scope, err := v.resolveActing(ctx, caller)
	if err != nil {
		return nil, err
	}
	if scope.Name == "" {
		return nil, contract.ErrNoCoordinatorScope
	}
	list, err := v.Conversations.List(ctx, state.ByAll, "")
	if err != nil {
		return nil, err
	}
	out := []contract.OpenRoot{}
	for i := range list {
		c := &list[i]
		if !domain.IsOpenSiblingRoot(linkOf(c), c.Phase == state.PhaseClosed, scope) {
			continue
		}
		members, err := v.directMemberEntries(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		if c.Phase == state.PhaseIdle && len(members) == 0 {
			continue // nothing this root ever handed off to — nothing to re-check
		}
		out = append(out, contract.OpenRoot{Name: c.Name, Title: c.Title, Brief: c.Brief, Phase: c.Phase, Members: members})
	}
	return out, nil
}

// directMemberEntries lists the entry names of rootID's own direct members.
func (v *Verbs) directMemberEntries(ctx context.Context, rootID string) ([]string, error) {
	list, err := v.Conversations.List(ctx, state.ByCausedBy, rootID)
	if err != nil {
		return nil, err
	}
	links := make([]domain.Link, 0, len(list))
	for i := range list {
		links = append(links, linkOf(&list[i]))
	}
	return domain.DirectMemberEntries(rootID, links), nil
}

// callerOf re-reads an authenticated caller by name.
func (v *Verbs) callerOf(ctx context.Context, name string) (*state.ConversationRecord, error) {
	caller, err := v.conversation(ctx, name)
	if err != nil {
		return nil, refuse(err)
	}
	return caller, nil
}

// resolveReadTarget defaults the target to the caller, then resolves a named
// target within the caller's own subtree.
func (v *Verbs) resolveReadTarget(ctx context.Context, caller *state.ConversationRecord, target string) (*state.ConversationRecord, error) {
	if target == "" || target == caller.Name {
		return caller, nil
	}
	t, err := v.conversationNamed(ctx, target)
	if err != nil {
		return nil, err
	}
	if !t.Live() {
		return nil, errSubtreeNotFound()
	}
	if err := v.requireInSubtree(ctx, t, caller.ID); err != nil {
		return nil, err
	}
	return t, nil
}

// resolveTreeTarget defaults the target to the caller, then resolves a named
// target within the caller's own subtree. Unlike a read, a tree target is not
// live-checked — a Closed root still has a subtree to draw.
func (v *Verbs) resolveTreeTarget(ctx context.Context, caller *state.ConversationRecord, target string) (*state.ConversationRecord, error) {
	if target == "" || target == caller.Name {
		return caller, nil
	}
	t, err := v.conversationNamed(ctx, target)
	if err != nil {
		return nil, err
	}
	if err := v.requireInSubtree(ctx, t, caller.ID); err != nil {
		return nil, err
	}
	return t, nil
}

// conversationNamed resolves a target name to its record, a name naming nothing
// refused as out-of-subtree (the caller learns nothing about which).
func (v *Verbs) conversationNamed(ctx context.Context, name string) (*state.ConversationRecord, error) {
	t, err := v.conversation(ctx, name)
	if err != nil {
		return nil, errSubtreeNotFound()
	}
	return t, nil
}

// requireInSubtree refuses a target outside the caller's own subtree, at any
// depth. An ancestry that cannot be read fails the read outright.
func (v *Verbs) requireInSubtree(ctx context.Context, target *state.ConversationRecord, ancestorID string) error {
	inScope, err := domain.DescendsFrom(linkOf(target), ancestorID, func(id string) (domain.Link, bool, error) {
		parent, err := state.ConversationByID(ctx, v.Conversations, id)
		if errors.Is(err, state.ErrNotFound) {
			return domain.Link{}, false, nil
		}
		if err != nil {
			return domain.Link{}, false, err
		}
		return linkOf(parent), true, nil
	})
	if err != nil {
		return refuse(err)
	}
	if !inScope {
		return &cqrs.Error{Code: cqrs.CodeForbidden, Detail: contract.ErrOutOfSubtree.Error()}
	}
	return nil
}

func errSubtreeNotFound() error {
	return &cqrs.Error{Code: cqrs.CodeNotFound, Detail: contract.ErrOutOfSubtree.Error()}
}
