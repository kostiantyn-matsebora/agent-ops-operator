// Package runtimes is the module that owns the runtime pod (manager-modulith
// design D3): the pod builder and the MCP compiler that fills it, the rules of
// which claim a volume resolves to and whether a conversation can carry
// context, how a pod that never started is classified and backed off, what
// egress mediation actually covers, whether a draining node releases an idle
// pod, and whether a repository list is consistent.
//
// It owns no state-store record: it builds pods FOR conversations. Another
// module reaches it through contract/ alone — three synchronous queries that
// resolve a backend, snapshot a capability's execution wiring and build a pod,
// run per pod provisioning and never per request. What a pod and its volumes
// are called is the kernel's.
//
// Until the conversations module moves (§10) the conversation reconciler and the
// dispatch edge still call the pod builder and the rules directly; they are
// transitional edges into this module's handler, and the contract is what they
// move onto.
package runtimes

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/runtimepod"
)

// Name is the module's name, the one a caller addresses it by.
const Name kernel.ModuleName = "runtimes"

// Config is the release's bootstrap runtime configuration — the floor every
// resolution falls back to, which is the chart's own.
type Config = runtimepod.Config

// DefaultStartDeadline bounds how long a runtime pod may sit without reaching
// Running, before the release overrides it.
const DefaultStartDeadline = domain.DefaultRuntimeStartDeadline

// WorkspaceLayoutProblem is the workspace-layout rule this module owns, handed
// to the modules that validate a holder's declaration so they never import it.
func WorkspaceLayoutProblem(ctx context.Context, c client.Reader, namespace string,
	capability agentopsv1alpha1.AgentCapabilitySpec) (reason, message string, ok bool) {

	return handler.WorkspaceLayoutProblem(ctx, c, namespace, capability)
}

// WorkspaceClaim is the workspace claim a route's persistence resolves to
// against the release defaults — the one rule that answers it, handed to the
// modules that need the answer without a pod.
func WorkspaceClaim(defaults Config) func(pipeline string, persistence *agentopsv1alpha1.PipelinePersistence) string {
	return func(pipeline string, persistence *agentopsv1alpha1.PipelinePersistence) string {
		_, workspace := runtimepod.ResolvePersistence(pipeline, persistence, defaults)
		return workspace
	}
}

// Deps is what the module needs from the composition. The module owns no
// collection; the conversations it builds pods for are handed in read-only.
type Deps struct {
	// Reader reads the AgentRuntime, AgentProfile and MCPConfig CRs, uncached as
	// production's API reader is.
	Reader client.Reader
	// Namespaces places the reads (control).
	Namespaces kernel.Namespaces
	// Conversations holds the conversations a pod is built for.
	Conversations state.Collection[state.ConversationRecord]
	// Runtime is the release's bootstrap config.
	Runtime Config
	// Client deletes a pod the drain releases; Recorder reports it. Both are
	// needed only when DrainEnabled.
	Client   client.Client
	Recorder record.EventRecorder
	// Inputs is the conversations' input queue, which the drain asks whether a
	// conversation needs its worker.
	Inputs *inputqueue.Queue
	// DrainEnabled is `rbac.drainAware`: off by default.
	DrainEnabled bool
	// MasterToken derives the token a Coordinator's conversation presents; empty
	// leaves the pod without one.
	MasterToken string
}

func (d Deps) validate() error {
	var missing []string
	if d.Reader == nil {
		missing = append(missing, "Reader")
	}
	if d.Conversations == nil {
		missing = append(missing, "Conversations")
	}
	if len(missing) > 0 {
		return fmt.Errorf("module %q: missing dependencies: %v", Name, missing)
	}
	return nil
}

// Entry is the module's composition function: it registers the queries on env.
// The module attaches no trigger — nothing in it reacts to a watch.
func Entry(d Deps) module.Entry {
	return func(env module.Env) ([]module.Trigger, error) {
		if err := d.validate(); err != nil {
			return nil, err
		}
		pods := &handler.Pods{
			Reader: d.Reader, Conversations: d.Conversations, Namespace: d.Namespaces.Control,
			Runtime: d.Runtime, MasterToken: d.MasterToken,
		}
		drain := &handler.Drain{
			Client: d.Client, Recorder: d.Recorder, Conversations: d.Conversations, Inputs: d.Inputs,
			EventRef: conversationRef(d.Namespaces.Conversations), Enabled: d.DrainEnabled,
		}
		for _, err := range []error{
			command.RegisterWithContext(env.Commands, drain.Release),
			query.Register(env.Queries, pods.Compile),
			query.Register(env.Queries, pods.Classify),
			query.Register(env.Queries, pods.Backoff),
			query.Register(env.Queries, pods.Resolve),
			query.Register(env.Queries, pods.Snapshot),
			query.Register(env.Queries, pods.Build),
		} {
			if err != nil {
				return nil, fmt.Errorf("module %q: register handlers: %w", Name, err)
			}
		}
		return nil, nil
	}
}

// conversationRef names a conversation for an event: what the cluster shows
// beside `kubectl describe conversation`.
func conversationRef(conversationsNamespace string) func(*state.ConversationRecord) *corev1.ObjectReference {
	return func(conv *state.ConversationRecord) *corev1.ObjectReference {
		return &corev1.ObjectReference{
			APIVersion: agentopsv1alpha1.GroupVersion.String(), Kind: "Conversation",
			Namespace: conversationsNamespace, Name: conv.Name, UID: types.UID(conv.ID),
		}
	}
}
