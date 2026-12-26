// Package wiring is the module that owns the Pipeline and AgentCapability
// kinds: their reconcilers, the capability and reference rules, the
// addressing grammar and the resolved-wiring query (manager-modulith design
// D3). It composes itself — Entry registers its handlers and returns its
// triggers — and another module reaches it through contract/ alone.
package wiring

import (
	"context"
	"errors"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/adapterkit"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/domain/configschema"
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
	claimants := &handler.Claimants{Reader: d.Reader, Control: d.Namespaces.Control}
	return errors.Join(
		command.Register(env.Commands, pipelines.Reconcile),
		command.Register(env.Commands, capabilities.Reconcile),
		query.Register(env.Queries, resolver.Resolve),
		query.Register(env.Queries, claimants.ForSource),
		query.Register(env.Queries, claimants.One),
		query.Register(env.Queries, handler.Rules{}.ParseAddressing),
		query.Register(env.Queries, handler.Rules{}.ExpectedRefs),
	)
}

// MissingCapabilityRefs names the references a capability spec holds that do
// not resolve — the one rule a Pipeline, an AgentCapability and a Coordinator's
// own capability are all validated by, for the modules that hold a capability and
// are handed it rather than importing it.
func MissingCapabilityRefs(ctx context.Context, c client.Reader, namespace string, spec agentopsv1alpha1.AgentCapabilitySpec) []string {
	return handler.MissingCapabilityRefs(ctx, c, namespace, spec)
}

// SchemaChecks answers the adapter schema questions — does a configSchema
// compile, does a config conform — with this module's own rule, for the modules
// that render adapters and are handed it rather than importing it.
func SchemaChecks() adapterkit.SchemaChecks { return schemaChecks{} }

type schemaChecks struct{}

func (schemaChecks) Compile(raw []byte) error {
	_, err := configschema.Compile(raw)
	return err
}

func (schemaChecks) Violations(raw, config []byte) (string, bool, error) {
	schema, err := configschema.Compile(raw)
	if err != nil {
		return "", false, err
	}
	violations := configschema.Validate(schema, config)
	return configschema.Summarize(violations, 0), len(violations) == 0, nil
}
