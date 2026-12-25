// Package coordination is the module that owns the Coordinator kind and the
// verbs of a composition: a Coordinator's own conversation invoking `agents[]`
// entries as members, a member's escalation bubbling to its parent, and the
// scoped close — with the rules that bound them (manager-modulith design D3):
// the cycle walk that refuses a repeated Coordinator, the per-level budgets, the
// scope of a close, and the root, member and escalate semantics.
//
// It composes itself — Entry registers its handlers and returns its triggers —
// and another module reaches it through contract/ alone. It reaches the others
// the same way: a member is opened, a conversation closed and an input appended
// through conversations/contract, never through the conversation code.
package coordination

import (
	"errors"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/trigger"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// Name is the module's name, the one a caller addresses it by.
const Name kernel.ModuleName = "coordination"

// Tokens derives the bearer tokens a caller presents. The derivation belongs to
// the channels side; the module is handed it, never imports it.
type Tokens = handler.Tokens

// WorkspaceClaimResolver is the workspace-claim rule the runtimes side owns.
type WorkspaceClaimResolver = handler.WorkspaceClaimResolver

// WorkspaceLayoutCheck is the workspace-layout rule the runtimes side owns.
type WorkspaceLayoutCheck = handler.WorkspaceLayoutCheck

// CapabilityRefsCheck is the capability-refs rule the wiring side owns.
type CapabilityRefsCheck = handler.CapabilityRefsCheck

// Deps is what the module needs from the composition. The module's own
// collection is handed in, so it is given only its own state.
type Deps struct {
	// Client reads and writes the Coordinator CRs. Its cache backs the trigger's
	// event mapping too.
	Client client.Client
	// Reader reads the Coordinator and Channel CRs a verb resolves, uncached as
	// production's API reader is.
	Reader client.Reader
	// Namespaces places the wiring reads (control).
	Namespaces kernel.Namespaces
	// Conversations holds the conversations whose budget, escalation and
	// provenance the verbs read and write.
	Conversations state.Collection[state.ConversationRecord]
	// Inputs is the conversations' input queue, read to tell a member with an
	// input waiting from an idle one. Nil reads none waiting.
	Inputs *inputqueue.Queue
	// Activity records the hop the topology draws for an invoke. Nil is inert.
	Activity *activity.Log
	// IconSync fetches a Coordinator's spec.icon. Nil in a test without one.
	IconSync *iconsync.Syncer
	// WorkspaceClaim resolves the workspace claim a `shared` entry resolves
	// against, over the release defaults the runtimes side holds.
	WorkspaceClaim WorkspaceClaimResolver
	// WorkspaceLayout and CapabilityRefs are the rules of the modules beside
	// this one, handed in so the module never imports them.
	WorkspaceLayout WorkspaceLayoutCheck
	CapabilityRefs  CapabilityRefsCheck
	// MasterToken derives every caller token; empty refuses every caller.
	MasterToken string
	Tokens      Tokens
}

func (d Deps) validate() error {
	var missing []string
	if d.Client == nil {
		missing = append(missing, "Client")
	}
	if d.Reader == nil {
		missing = append(missing, "Reader")
	}
	if d.Conversations == nil {
		missing = append(missing, "Conversations")
	}
	if d.WorkspaceLayout == nil {
		missing = append(missing, "WorkspaceLayout")
	}
	if d.WorkspaceClaim == nil {
		missing = append(missing, "WorkspaceClaim")
	}
	if d.CapabilityRefs == nil {
		missing = append(missing, "CapabilityRefs")
	}
	if d.Tokens.Coordinator == nil || d.Tokens.ChannelReader == nil {
		missing = append(missing, "Tokens")
	}
	if len(missing) > 0 {
		return fmt.Errorf("module %q: missing dependencies: %v", Name, missing)
	}
	return nil
}

// Entry is the module's composition function: it registers the handlers on env
// and returns the triggers the caller attaches to the controller manager.
func Entry(d Deps) module.Entry {
	return func(env module.Env) ([]module.Trigger, error) {
		if err := d.validate(); err != nil {
			return nil, err
		}
		if err := register(env, d); err != nil {
			return nil, err
		}
		return []module.Trigger{&trigger.Coordinator{Reader: d.Client, Commands: env.Commands}}, nil
	}
}

func register(env module.Env, d Deps) error {
	verbs := &handler.Verbs{
		Reader: d.Reader, Namespace: d.Namespaces.Control, Conversations: d.Conversations, Inputs: d.Inputs, Activity: d.Activity,
		Commands: env.Commands, MasterToken: d.MasterToken, Tokens: d.Tokens,
	}
	coordinators := &handler.Coordinators{
		Client: d.Client, WorkspaceClaim: d.WorkspaceClaim, IconSync: d.IconSync,
		WorkspaceLayout: d.WorkspaceLayout, CapabilityRefs: d.CapabilityRefs,
	}
	if err := errors.Join(
		command.RegisterWithContext(env.Commands, verbs.Invoke),
		command.RegisterWithContext(env.Commands, verbs.CloseCoordinated),
		command.RegisterWithContext(env.Commands, verbs.Escalate),
		command.RegisterWithContext(env.Commands, verbs.StampMove),
		command.Register(env.Commands, coordinators.Reconcile),
		// A conversation's commands run in order, different conversations in
		// parallel. The close is keyed on its TARGET, the root of its cascade.
		command.Route(env.Commands, func(c contract.CloseCoordinated) string { return c.Conversation }),
		command.Route(env.Commands, func(c contract.Escalate) string { return c.Conversation }),
		query.Register(env.Queries, verbs.Authenticate),
		query.Register(env.Queries, verbs.AuthenticateChannelReader),
		query.Register(env.Queries, verbs.Read),
		query.Register(env.Queries, verbs.ListAgents),
		query.Register(env.Queries, verbs.Tree),
		query.Register(env.Queries, verbs.OpenRoots),
	); err != nil {
		return fmt.Errorf("module %q: register handlers: %w", Name, err)
	}
	return nil
}
