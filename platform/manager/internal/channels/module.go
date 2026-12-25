// Package channels is the module that owns chat delivery: the Channel and
// ChannelAdapter kinds, the outbound op queue and its get/ack/done contract
// with an adapter, the one fan-out of a conversation's thread to its bound
// channels, and the rules that say what a message is and how an op is named
// (manager-modulith design D3). Origination — the router that turns a person's
// message into a conversation — is the conversations module's, and the
// coordinator verbs are coordination's; neither is here.
//
// It composes itself — Entry registers its handlers and returns its triggers —
// and another module reaches it through contract/ alone.
package channels

import (
	"context"
	"errors"
	"fmt"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/trigger"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/adapterkit"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// Name is the module's name, the one a caller addresses it by.
const Name kernel.ModuleName = "channels"

// Adapter is what the ChannelAdapter handler injects into the workloads it
// renders.
type Adapter struct {
	// ManagerURL is injected as MANAGER_URL (the adapter contract endpoint).
	ManagerURL string
	// MasterToken derives per-adapter contract tokens; empty disables auth
	// injection.
	MasterToken string
	// FloorServiceAccount is the release's floor account.
	FloorServiceAccount string
	// ConversationNamespace is injected as CONVERSATION_NAMESPACE.
	ConversationNamespace string
}

// Deps is what the module needs from the composition. The module's own
// collections are handed in, so it is given only its own state.
type Deps struct {
	// Client reads and writes the Channel and ChannelAdapter CRs and their
	// workloads. Its cache backs the triggers' event mapping too.
	Client client.Client
	// Reader reads the objects that stay Kubernetes objects under any backend,
	// uncached as production's API reader is.
	Reader client.Reader
	// Scheme owns the workloads the adapter handler renders.
	Scheme *runtime.Scheme
	// Namespaces places the Channel reads (control).
	Namespaces kernel.Namespaces
	// Ops is the op queue every producer enqueues through and the HTTP edge
	// reads. The module runs its loop and serves its ack and done.
	Ops *OpQueue
	// Conversations, Runs and Blobs are what the fan-out reads: a
	// conversation, its run history and a queued input's payload.
	Conversations state.Collection[state.ConversationRecord]
	Runs          state.Appended[state.ConversationRecord, state.Run]
	Blobs         state.Blobs
	// Inputs is the conversations' input queue, whose waiting inputs the
	// fan-out delivers beside the record's own. Nil reads none.
	Inputs *inputqueue.Queue
	// PipelineName names the Pipeline a conversation was opened by, for the
	// signal card. The wiring side's read, handed in so delivery never reaches
	// for it.
	PipelineName func(ctx context.Context, conv *state.ConversationRecord) string
	// AdapterState releases a deleted Channel's adapter-state keys.
	AdapterState state.Collection[string]
	// Registry resolves in-process (built-in) channel types, for Served.
	Registry *Registry
	// IconSync fetches spec.icon. Nil in a test without one.
	IconSync *iconsync.Syncer
	// SchemaChecks compiles and applies a configSchema — the rule belongs to
	// the wiring side, handed in so the module never imports it.
	SchemaChecks adapterkit.SchemaChecks
	// Adapter configures the workloads the ChannelAdapter handler renders.
	Adapter Adapter
}

func (d Deps) validate() error {
	var missing []string
	if d.Client == nil {
		missing = append(missing, "Client")
	}
	if d.Reader == nil {
		missing = append(missing, "Reader")
	}
	if d.Ops == nil {
		missing = append(missing, "Ops")
	}
	if d.Conversations == nil || d.Runs == nil || d.Blobs == nil {
		missing = append(missing, "Conversations, Runs and Blobs")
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
		channelsHandler := &handler.Channels{Client: d.Client, Registry: d.Registry, IconSync: d.IconSync, Checks: d.SchemaChecks}
		adapters := &handler.Adapters{
			Client: d.Client, Scheme: d.Scheme, ManagerURL: d.Adapter.ManagerURL, MasterToken: d.Adapter.MasterToken,
			FloorServiceAccount: d.Adapter.FloorServiceAccount, ConversationNamespace: d.Adapter.ConversationNamespace,
			IconSync: d.IconSync, Checks: d.SchemaChecks,
		}
		deliver := &handler.Deliver{Queue: d.Ops}
		status := &handler.Status{Client: d.Client, Reader: d.Reader, Namespace: d.Namespaces.Control}
		fanOut := &handler.FanOut{
			Env: handler.Env{
				Reader: d.Reader, Blobs: d.Blobs, Inputs: d.Inputs, Conversations: d.Conversations,
				Namespace: d.Namespaces.Control, PipelineName: d.PipelineName,
			},
			Ops: d.Ops, Conversations: d.Conversations, Runs: d.Runs,
		}
		outbox := &handler.Outbox{Ops: d.Ops}
		surface := &handler.Surface{Reader: d.Reader, Namespace: d.Namespaces.Control, Ops: d.Ops, Queries: env.Queries}
		if err := errors.Join(
			command.RegisterWithContext(env.Commands, outbox.Enqueue),
			query.Register(env.Queries, outbox.DeleteOpPending),
			query.Register(env.Queries, surface.ChannelExists),
			query.Register(env.Queries, surface.ChatText),
			command.RegisterWithContext(env.Commands, surface.Notify),
			command.RegisterWithContext(env.Commands, channelsHandler.Reconcile),
			command.RegisterWithContext(env.Commands, adapters.Reconcile),
			command.RegisterWithContext(env.Commands, deliver.Acknowledge),
			command.RegisterWithContext(env.Commands, deliver.Complete),
			command.RegisterWithContext(env.Commands, status.Set),
			command.RegisterWithContext(env.Commands, fanOut.Handle),
		); err != nil {
			return nil, fmt.Errorf("module %q: register handlers: %w", Name, err)
		}
		return []module.Trigger{
			&trigger.Channel{Reader: d.Client, AdapterState: d.AdapterState, Commands: env.Commands},
			&trigger.Adapter{Commands: env.Commands},
			&trigger.Queue{Run: d.Ops.Run},
		}, nil
	}
}
