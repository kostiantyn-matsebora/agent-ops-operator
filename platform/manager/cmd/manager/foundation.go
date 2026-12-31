package main

import (
	"context"
	"os"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	commandnats "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command-nats"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/consumer"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/cachescope"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconfetch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/tracehub"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals"
)

// adapterTokenEnv names the master secret every adapter's contract token is
// derived from; the chart injects it, and it is read once at startup.
const adapterTokenEnv = "ADAPTER_TOKEN" //nolint:gosec // env var name, not a credential

// foundation is everything the module entries are composed over: the
// controller manager, the state stores, the command bus and its processors,
// and the values read from configuration once (manager-modulith design D8).
type foundation struct {
	mgr        ctrl.Manager
	namespaces kernel.Namespaces
	backend    string

	adapterToken    string
	replicaIdentity string
	controlURL      string

	stores            state.Stores
	signalCollections signals.Collections
	bus               command.Transport
	commands          *command.Processor
	queries           *query.Processor
	acts              *activity.Log
	registry          *channels.Registry
	ops               *channels.OpQueue
	inputs            *inputqueue.Queue
	iconSync          *iconsync.Syncer

	// One breaker, both edges. The HTTP API feeds it runs that could not reach
	// their context; the reconciler feeds it pods that could not attach their
	// volume. Two instances would be two judgements about whether storage is
	// down, disagreeing at the worst possible moment.
	breaker       *conversations.Breaker
	runtimeConfig runtimes.Config
	cooldowns     *signals.CooldownBook
	// router is the conversations module's lifecycle service, built by its
	// entry and handed to the HTTP edge.
	router *conversations.Router

	maxActive  int
	maxMembers int

	// trace is the in-process live-trace fan-out (runtime-trace design D3):
	// one Hub, fed by POST /work/trace and read by GET /channel/trace/stream,
	// both routed through the leader proxy so they always meet in the same
	// process.
	trace *tracehub.Hub
	// traceReach answers the trace stream's one scope question per
	// subscriber (design D5, channel-adapter contract MGR-17).
	traceReach *channels.TraceReach
}

// moduleEnv is what a module's entry registers its handlers on.
func (f *foundation) moduleEnv() module.Env {
	return module.Env{Commands: f.commands, Queries: f.queries, Bus: f.bus}
}

// openFoundation reads the configuration and opens what every module shares.
// It exits the process, naming the step, when one cannot be opened.
func openFoundation() *foundation {
	f := &foundation{adapterToken: os.Getenv(adapterTokenEnv)}
	// The namespace pair (split-conversation-namespace): CONVERSATION_NAMESPACE
	// defaults to NAMESPACE, so a single-namespace install resolves to two
	// equal strings and takes the exact same code path as the pair diverging —
	// nothing here or downstream ever branches on whether they differ.
	f.namespaces = kernel.Resolve(env("NAMESPACE", "agent-ops"), os.Getenv("CONVERSATION_NAMESPACE"))

	var err error
	// The state backend is validated before anything connects to a cluster: a
	// name this binary does not carry is a deployment mistake, and it must stop
	// the process with the name in the message rather than run on the wrong one.
	f.backend, err = stateBackendFromEnv()
	exitOnSetupError("state backend", err)
	// The command bus's backend (async-command-bus design D-1) is resolved and
	// validated here too, before anything connects to a cluster: a name this
	// binary does not carry, or memory selected above one replica (design D-13),
	// is a deployment mistake that must stop the process now, independent of
	// STATE_BACKEND — an install may run the kube state store with the nats
	// command bus, or the reverse.
	busBackend, err := commandnats.BackendFromEnv(managerReplicas())
	exitOnSetupError("command bus backend", err)

	// This process's own identity, which the HTTP edge's leader proxy compares
	// (prefix-matched) against the leader-election Lease's HolderIdentity. The
	// hostname is the pod name in Kubernetes.
	if f.replicaIdentity, err = os.Hostname(); err != nil {
		f.replicaIdentity = "unknown"
	}

	f.mgr = newControllerManager(f.namespaces)
	f.stores, f.signalCollections, err = newStateStores(f.backend, f.mgr, f.namespaces)
	exitOnSetupError("state store", err, "backend", f.backend)
	// Opening the command bus needs the controller manager, for the nats
	// backend's readiness check.
	f.bus, err = newCommandTransport(f.mgr, f.namespaces.Control)
	exitOnSetupError("command bus", err, "backend", busBackend)

	f.openProcessors()
	f.resolveSettings()
	return f
}

// newControllerManager builds the controller manager. Each kind is cached only
// in the namespace its Role grants — see cachescope.Options.
func newControllerManager(namespaces kernel.Namespaces) ctrl.Manager {
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme,
		Cache:                  cachescope.Options(namespaces),
		Metrics:                metricsserver.Options{BindAddress: env("METRICS_ADDR", ":9090")},
		HealthProbeBindAddress: env("PROBE_ADDR", ":8081"),
		LeaderElection:         true,
		LeaderElectionID:       "agentops-manager.agentops.dev",
		// Leader election stays pinned to the CONTROL namespace always — the
		// Lease is a control-plane object, whatever the conversations
		// namespace resolves to.
		LeaderElectionNamespace: namespaces.Control,
	})
	exitOnSetupError("manager", err)
	return mgr
}

// openProcessors builds the shared processors and the queues over the bus.
func (f *foundation) openProcessors() {
	// The shared command processor: the transport is plugged once. Every
	// module registers its handlers on it, and their triggers Send/Post by
	// contract.
	f.commands = command.NewProcessor(nil)
	command.Plug(f.commands).Transport(f.bus).Lane(command.QueueConversation).Apply()
	f.queries = query.NewProcessor()
	// Per-hop telemetry: bounded, in-memory, lossy by design. Every emission
	// site feeds THIS log, and the log fans out to the Prometheus registry — one
	// instrumentation pass, two consumers, so the console's stream and the
	// cluster's charts cannot drift apart.
	f.acts = activity.New(envInt("ACTIVITY_BUFFER", activity.DefaultSize))
	// Built-in channel types register in-process providers here; every other
	// type is served by an external adapter consuming the op queue over
	// /channel/*. The manager reads no secrets — adapter auth arrives via env
	// (ADAPTER_TOKEN), transport credentials live adapter-side.
	f.registry = channels.NewRegistry()
	f.ops = channels.NewQueue(channels.QueueDeps{
		Conversations: f.stores.Conversations, Runs: f.stores.Runs, Registry: f.registry, Activity: f.acts,
		Transport: f.bus, Concurrency: consumer.ConcurrencyFromEnv(), ReceiptAdapters: command.ReceiptAdaptersFromEnv(),
		// One queue per Channel resource (design D-10): an adapter's poll drains the
		// queue of every Channel naming it. The informer cache answers which, so a
		// replica that has just restarted claims at once instead of waiting for the
		// bus feed to show it a channel. Wiring-only read: every Channel this
		// answers from is a control-plane CR.
		ChannelsFor: channelsForAdapter(f.mgr.GetClient(), f.namespaces.Control),
	})
	// The conversations' input queue: the durable convoy queue every input is
	// submitted to and every runtime pod's work is claimed from, over the same
	// bus as every other queue.
	f.inputs = &inputqueue.Queue{Bus: f.bus, Conversations: f.stores.Conversations}
	// The live-trace fan-out (runtime-trace design D1-D3): in-memory only, no
	// persistence, no replay — a restart (or a non-leader process) simply
	// starts with no subscribers and no backlog, which is the design, not a
	// gap.
	f.trace = tracehub.New()
	f.traceReach = channels.NewTraceReach(channels.TraceReachDeps{
		Reader: f.mgr.GetClient(), Namespace: f.namespaces.Control, Conversations: f.stores.Conversations,
	})
}

// resolveSettings reads the values several modules share.
func (f *foundation) resolveSettings() {
	// CONTROL_URL keeps addressing the manager's own FQDN in the CONTROL
	// namespace always — a runtime pod dials out of the conversations
	// namespace to reach it, never the reverse.
	f.controlURL = env("CONTROL_URL", inClusterScheme+"://agentops-manager."+f.namespaces.Control+".svc.cluster.local:8080")
	f.iconSync = iconSyncFromEnv(f.stores.Icons)

	var deprecatedCap bool
	f.maxActive, deprecatedCap = maxActiveConversations()
	if deprecatedCap {
		ctrl.Log.WithName("setup").Info("MAX_RUNTIMES is deprecated and is removed after one release — "+
			"set MAX_ACTIVE_CONVERSATIONS (chart: maxActiveConversations) instead", "cap", f.maxActive)
	}
	// Independent of maxActive: a Coordinator member draws from its own pool,
	// never the conversations one (separate-member-slot-pool).
	f.maxMembers = maxActiveMembers()
	f.breaker = conversations.NewStorageBreaker()
	f.runtimeConfig = runtimeConfigFromEnv(f.controlURL)
	f.cooldowns = signals.NewCooldownBook()
}

// iconSyncFromEnv builds the icon fetcher. ICON_FETCH_ENABLED=false leaves it
// nil, and every reconciler treats a nil *iconsync.Syncer as a no-op — every
// reference then stays on its kind default, with no outbound reach at all.
func iconSyncFromEnv(library state.IconLibrary) *iconsync.Syncer {
	if !envBool("ICON_FETCH_ENABLED") {
		return nil
	}
	timeout := envSeconds("ICON_FETCH_TIMEOUT_SECONDS")
	if timeout == 0 {
		timeout = iconfetch.DefaultTimeout
	}
	return iconsync.New(library, iconfetch.Config{
		ServiceTemplate: env("ICON_FETCH_SERVICE_TEMPLATE", iconfetch.DefaultServiceTemplate),
		SizeCap:         int64(envInt("ICON_FETCH_SIZE_CAP_BYTES", int(iconfetch.DefaultSizeCap))),
		Timeout:         timeout,
	})
}

// runtimeConfigFromEnv is the bootstrap execution config the reconciler builds
// pods from and dispatch asks whether this deployment can carry context.
func runtimeConfigFromEnv(controlURL string) runtimes.Config {
	return runtimes.Config{
		Image:          env("RUNTIME_IMAGE", ""),
		ServiceAccount: env("RUNTIME_SA", "agentops-runtime"),
		ControlURL:     controlURL,
		IdleTTLMinutes: envInt("RUNTIME_IDLE_TTL_M", 1),
		// THE RELEASE-WIDE CLAIMS, and the only place they enter the manager.
		// They are the bottom of the persistence chain — what a route binding
		// nothing resolves to — and they arrive here rather than on an
		// AgentRuntime because a runtime declares no volume. HOME_PVC is GONE,
		// not dual-read (bootstrapContextClaim).
		ContextPVC:   bootstrapContextClaim(),
		WorkspacePVC: os.Getenv("WORKSPACE_PVC"),
		// NO nodeSelector: it pinned one cluster's own label as every install's
		// default. An install that wants placement sets it on the AgentRuntime
		// or through `runtime.nodeSelector`.
		Command: commandFromEnv(),
		// The sidecar that keeps context durable when a runtime declares
		// contextSync. Release-wide, like the manager's own image. Empty
		// disables sidecar mode outright, so a chart that has not been
		// upgraded cannot half-apply it.
		ContextSyncImage: env("CONTEXT_SYNC_IMAGE", ""),
		// Empty disables mediation outright, the same way: a redirect with no
		// proxy to answer it is a pod that reaches nothing.
		EgressProxyImage:     env("EGRESS_PROXY_IMAGE", ""),
		EgressInitImage:      env("EGRESS_INIT_IMAGE", ""),
		ContextLiveSizeLimit: env("CONTEXT_LIVE_SIZE_LIMIT", "4Gi"),
		// The workspace-sync init container's image (multi-repo-workspace
		// design D4). Empty disables it outright.
		WorkspaceSyncImage: env("WORKSPACE_SYNC_IMAGE", ""),
	}
}

// channelsForAdapter answers which Channels name an adapter, from the informer
// cache. A failed list is logged and answers none.
func channelsForAdapter(c client.Client, namespace string) func(ctx context.Context, adapter string) []string {
	return func(ctx context.Context, adapter string) []string {
		var list agentopsv1alpha1.ChannelList
		if err := c.List(ctx, &list, client.InNamespace(namespace)); err != nil {
			ctrl.Log.WithName("setup").Error(err, "list channels for the adapter's queues", "adapter", adapter)
			return nil
		}
		var names []string
		for i := range list.Items {
			if list.Items[i].Spec.Adapter == adapter {
				names = append(names, list.Items[i].Name)
			}
		}
		return names
	}
}

// legacyConfigMapNamespaces is where an earlier release built MCP ConfigMaps
// that the sweep must still look at: the control namespace, when it is not the
// conversations one. Equal namespaces need no second look.
func legacyConfigMapNamespaces(ns kernel.Namespaces) []string {
	if ns.Control == ns.Conversations {
		return nil
	}
	return []string{ns.Control}
}
