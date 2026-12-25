package handler

import (
	"context"
	"fmt"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	conversations "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// Invoke is the manager's half of the MCP `invoke(agent, task)` verb: resolve
// the named `agents[]` entry against the Coordinator the CALLER acts for,
// refuse a cycle or a spent budget, then create or attach a member conversation
// and hand it the task.
//
// The caller resolves which Coordinator it acts for the SAME way the
// Coordinator-owner reach class does: its own `coordinatorRef` when it is itself
// a Coordinator's root, or — failing that — the uncaused root its `causedBy`
// chain leads to. This is what lets an ORDINARY `agents[]` member invoke a
// sibling entry of its own Coordinator, which `coordinator-self-heal` requires
// of the reaper. A caller that resolves to no Coordinator at all (an ordinary
// Pipeline-addressed conversation) is refused.
func (v *Verbs) Invoke(ctx context.Context, c contract.InvokeMember) (contract.MemberInvoked, error) {
	res, err := v.invoke(ctx, c)
	return res, refuse(err)
}

// invocation is one resolved invoke: who calls, the Coordinator it acts for and
// the `agents[]` entry it names.
type invocation struct {
	caller       *state.ConversationRecord
	co           *agentopsv1alpha1.Coordinator
	entry        *agentopsv1alpha1.CoordinatorAgentEntry
	task         string
	initiationID string
}

func (v *Verbs) invoke(ctx context.Context, c contract.InvokeMember) (contract.MemberInvoked, error) {
	in, err := v.resolveInvocation(ctx, c)
	if err != nil {
		return contract.MemberInvoked{}, err
	}
	return v.invokeResolved(ctx, in)
}

// invokeResolved applies the refusals to a resolved invocation, then opens a
// member or hands the task to the live one it reuses.
func (v *Verbs) invokeResolved(ctx context.Context, in invocation) (contract.MemberInvoked, error) {
	if err := v.refuseCycleOrSpentBudget(ctx, in.caller, in.entry); err != nil {
		return contract.MemberInvoked{}, err
	}
	member, _, findErr := v.findReusableMember(ctx, in.caller.ID, in.entry.Name, in.initiationID)
	if findErr != nil {
		return contract.MemberInvoked{}, findErr
	}
	if err := v.refuseSpentParallelism(ctx, in.caller, member); err != nil {
		return contract.MemberInvoked{}, err
	}
	if member == nil {
		return v.openMember(ctx, in)
	}
	if err := v.appendInput(ctx, conversations.AppendInput{
		Conversation: member.Name, Payload: in.task, From: in.caller.Name, Entry: in.entry.Name,
	}); err != nil {
		return contract.MemberInvoked{}, err
	}
	v.emitAgentInvoked(in.co, in.entry, member.Name)
	return contract.MemberInvoked{Member: member.Name, Created: false}, nil
}

// resolveInvocation reads the caller, the Coordinator it acts for and the entry
// it names, refusing a closed caller, one that acts for no Coordinator and an
// entry the Coordinator does not declare.
func (v *Verbs) resolveInvocation(ctx context.Context, c contract.InvokeMember) (invocation, error) {
	caller, err := v.conversation(ctx, c.Caller)
	if err != nil {
		return invocation{}, err
	}
	if caller.Phase == state.PhaseClosed {
		return invocation{}, contract.ErrCallerClosed
	}
	scope, err := v.resolveActing(ctx, caller)
	if err != nil {
		return invocation{}, err
	}
	if scope.Name == "" {
		return invocation{}, contract.ErrNotCoordinatorRoot
	}
	co, err := v.coordinator(ctx, scope.Name)
	if err != nil {
		return invocation{}, err
	}
	entry := co.AgentEntry(c.Agent)
	if entry == nil {
		return invocation{}, contract.ErrUnknownAgent
	}
	// The member's correlation id, minted by THIS invoke — the sender of the
	// work, per the one id-ownership rule every lane obeys.
	return invocation{caller: caller, co: co, entry: entry, task: c.Task, initiationID: domain.InvokeInitiationID(entry.Name)}, nil
}

// openMember creates the member through the conversations contract, counts it
// against the caller's budget and settles the race with a caller that closed in
// the meantime.
func (v *Verbs) openMember(ctx context.Context, in invocation) (contract.MemberInvoked, error) {
	created, err := command.SendWithContext[conversations.CreateMember, conversations.MemberCreated](v.Commands, ctx,
		conversations.CreateMember{
			Caller: in.caller.Name, Coordinator: in.co.Name, Entry: in.entry.Name, Task: in.task, InitiationID: in.initiationID,
		})
	if err != nil {
		return contract.MemberInvoked{}, err
	}
	if err := v.bumpAgentsInvoked(ctx, in.caller.Name); err != nil {
		return contract.MemberInvoked{}, err
	}
	if err := v.closeMemberIfCallerClosed(ctx, in.caller.Name, created.Name); err != nil {
		return contract.MemberInvoked{}, err
	}
	v.emitAgentInvoked(in.co, in.entry, created.Name)
	return contract.MemberInvoked{Member: created.Name, Created: true}, nil
}

// emitAgentInvoked records the hop the topology draws: the Coordinator to the
// agent its entry names. It fires for EVERY invoke, a fresh member and a task
// handed to a live one alike — conversation.created joins two conversations,
// neither a wiring node, and exists only for a new member, so on its own the
// edge stayed dark for most calls.
func (v *Verbs) emitAgentInvoked(co *agentopsv1alpha1.Coordinator, entry *agentopsv1alpha1.CoordinatorAgentEntry, member string) {
	target := activity.Node(activity.NodeCapability, "")
	switch {
	case entry.CapabilityRef != nil:
		target = activity.Node(activity.NodeCapability, entry.CapabilityRef.Name)
	case entry.CoordinatorRef != nil:
		target = activity.Node(activity.NodeCoordinator, entry.CoordinatorRef.Name)
	}
	v.Activity.Emit(activity.Event{
		Kind:         activity.KindAgentInvoked,
		From:         activity.Node(activity.NodeCoordinator, co.Name),
		To:           target,
		Conversation: member,
		Detail:       "invoked as " + entry.Name,
	})
}

// closeMemberIfCallerClosed is the other half of ErrCallerClosed. The check at
// the top of invoke reads the caller BEFORE the member exists, so a close that
// lands between that read and the member's creation would leave one open member
// under a closed ancestor.
//
// Re-reading the caller AFTER the member exists settles it either way. If the
// close landed first, this sees Closed and closes the member. If it lands
// later, its second sweep runs after the close write, which is after this read,
// which is after the member was created, so the sweep finds it.
func (v *Verbs) closeMemberIfCallerClosed(ctx context.Context, callerName, memberName string) error {
	fresh, err := v.conversation(ctx, callerName)
	if err != nil {
		return state.IgnoreNotFound(err)
	}
	if fresh.Phase != state.PhaseClosed {
		return nil
	}
	reason := fresh.CloseReason
	if reason == "" {
		reason = "the calling conversation closed"
	}
	if err := v.closeConversation(ctx, memberName, reason, false); err != nil {
		return err
	}
	return contract.ErrCallerClosed
}

// refuseCycleOrSpentBudget is invoke's two refusals: an entry naming a
// Coordinator already in the caller's chain, and a spent maxAgents budget (which
// also escalates the caller budget-exceeded).
func (v *Verbs) refuseCycleOrSpentBudget(ctx context.Context, caller *state.ConversationRecord,
	entry *agentopsv1alpha1.CoordinatorAgentEntry) error {

	if entry.CoordinatorRef != nil {
		ancestry, err := v.ancestry(ctx, caller)
		if err != nil {
			return err
		}
		if domain.CoordinatorChain(ancestry)[entry.CoordinatorRef.Name] {
			return contract.ErrCoordinatorCycle
		}
	}
	budget := budgetOf(caller)
	if !domain.AgentsSpent(budget) {
		return nil
	}
	if err := v.escalate(ctx, caller, domain.AgentsDigest(*budget)); err != nil {
		return fmt.Errorf("%w, and escalating on it failed: %w", contract.ErrMaxAgents, err)
	}
	return contract.ErrMaxAgents
}

// refuseSpentParallelism enforces `limits.maxParallelMembers`: an invoke that
// would put one more member to work than the cap allows is refused with a
// retryable error, and nothing is closed.
//
// WORKING means a live direct member with a task pending or running
// (inputqueue.NeedsWorker, the one definition of busy). An idle member does not
// count, so a coordinator that keeps finished members around is never starved
// by them. Re-tasking a member that is ALREADY working adds no parallelism and
// is never refused. target is that member, or nil for an invoke that will create
// one.
//
// The count and the append are not one atomic step. Two invokes landing in the
// same instant can both pass and overshoot the cap by the width of that race.
// The cap is a bound on cost, not an exclusion lock, so it does not pay for
// serialising every invoke on one record.
func (v *Verbs) refuseSpentParallelism(ctx context.Context, caller, target *state.ConversationRecord) error {
	limit := domain.ParallelismLimit(budgetOf(caller))
	if limit == 0 {
		return nil
	}
	if target != nil && inputqueue.NeedsWorker(target, inputqueue.Queued(ctx, v.Inputs, target.Name)) {
		return nil
	}
	list, err := v.Conversations.List(ctx, state.ByCausedBy, caller.ID)
	if err != nil {
		return err
	}
	working := int32(0)
	for i := range list {
		m := &list[i]
		if domain.IsLiveMemberOf(linkOf(m), m.Phase == state.PhaseClosed, caller.ID) && inputqueue.NeedsWorker(m, inputqueue.Queued(ctx, v.Inputs, m.Name)) {
			working++
		}
	}
	return domain.RefuseSpentParallelism(limit, working)
}

// findReusableMember is conversation-provenance's reuse rule: a live
// conversation with the same correlationId AND the same (parent, entry) — depth
// plays no part. parentID is the caller's ID: CausedBy.Parent holds the ID,
// never the name, so a reused name never reattaches to a prior life's member.
// found says whether one exists.
func (v *Verbs) findReusableMember(ctx context.Context, parentID, entryName, initiationID string) (*state.ConversationRecord, bool, error) {
	list, err := v.Conversations.List(ctx, state.ByCorrelationID, initiationID)
	if err != nil {
		return nil, false, err
	}
	for i := range list {
		c := &list[i]
		if c.Phase == state.PhaseClosed {
			continue
		}
		if link := linkOf(c); link.Caused && link.ParentID == parentID && link.Entry == entryName {
			return c, true, nil
		}
	}
	return nil, false, nil
}

// bumpAgentsInvoked increments a Coordinator-rooted conversation's own
// AgentsInvoked count under optimistic concurrency. Counted only on an actual
// new member: reattaching to one already live is not inviting a new agent.
func (v *Verbs) bumpAgentsInvoked(ctx context.Context, convName string) error {
	_, err := state.Mutate(ctx, v.Conversations, state.Key(convName), func(rec *state.ConversationRecord) error {
		if rec.Budget != nil { // nil: not itself a Coordinator's root, nothing to bump
			rec.Budget.AgentsInvoked++
		}
		return nil
	})
	return err
}
