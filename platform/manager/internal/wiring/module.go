// Package wiring is the module that owns the Pipeline and AgentCapability
// kinds: their reconcilers, the capability and reference rules, the
// addressing grammar and the resolved-wiring query (manager-modulith design
// D3). It composes itself — Entry registers its handlers and returns its
// triggers — and another module reaches it through contract/ alone.
package wiring

import (
	"errors"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/trigger"
)

// Name is the module's name, the one a caller addresses it by.
const Name kernel.ModuleName = "wiring"

// Deps is what the module needs from the composition. The module owns no
// state-store record, so there is no collection here: its objects are the
// CRs the client reads and writes.
type Deps struct {
	// Client reads and writes the wiring CRs. Its cache backs the triggers'
	// event mapping too.
	Client client.Client
	// Reader answers the resolved-wiring query, uncached as production's
	// API reader is.
	Reader client.Reader
	// Namespaces places a bound claim (conversations) and the wiring read
	// (control).
	Namespaces kernel.Namespaces
	// IconSync fetches a Pipeline's spec.icon. Nil in a test without one.
	IconSync *iconsync.Syncer
	// WorkspaceLayout is the workspace-layout rule the runtimes side owns,
	// handed in so the module never imports it.
	WorkspaceLayout handler.WorkspaceLayoutCheck
}

func (d Deps) validate() error {
	var missing []string
	if d.Client == nil {
		missing = append(missing, "Client")
	}
	if d.Reader == nil {
		missing = append(missing, "Reader")
	}
	if d.WorkspaceLayout == nil {
		missing = append(missing, "WorkspaceLayout")
	}
	if len(missing) > 0 {
		return fmt.Errorf("module %q: missing dependencies: %v", Name, missing)
	}
	return nil
}

// Entry is the module's composition function: it registers the handlers on
// env and returns the triggers the caller attaches to the controller manager.
func Entry(d Deps) module.Entry {
	return func(env module.Env) ([]module.Trigger, error) {
		if err := d.validate(); err != nil {
			return nil, err
		}
		if err := register(env, d); err != nil {
			return nil, err
		}
		return []module.Trigger{
			&trigger.Pipeline{Reader: d.Client, Commands: env.Commands},
			&trigger.AgentCapability{Reader: d.Client, Commands: env.Commands},
		}, nil
	}
}

func register(env module.Env, d Deps) error {
	pipelines := &handler.Pipelines{
		Client:                 d.Client,
		ConversationsNamespace: d.Namespaces.Conversations,
		IconSync:               d.IconSync,
		WorkspaceLayout:        d.WorkspaceLayout,
	}
	capabilities := &handler.AgentCapabilities{Client: d.Client}
	resolver := &handler.Resolver{Reader: d.Reader, Control: d.Namespaces.Control}
	return errors.Join(
		command.Register(env.Commands, pipelines.Reconcile),
		command.Register(env.Commands, capabilities.Reconcile),
		query.Register(env.Queries, resolver.Resolve),
	)
}
