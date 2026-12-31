package main

import (
	"context"
	"fmt"
	"os"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/adapterkit"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/claimants"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring"
)

// composeModule runs one module's entry over env and hands each trigger it
// returned to the controller manager (design D8): a reconciler is attached
// through its SetupWithManager, so the manager's leader election gates it as
// it always did; any other trigger runs as a leader-gated runnable.
func composeModule(mgr ctrl.Manager, env module.Env, entry module.Entry) error {
	triggers, err := entry(env)
	if err != nil {
		return err
	}
	for _, t := range triggers {
		if a, ok := t.(module.Attacher); ok {
			if err := a.SetupWithManager(mgr); err != nil {
				return fmt.Errorf("attach %T: %w", t, err)
			}
			continue
		}
		if err := mgr.Add(manager.RunnableFunc(func(ctx context.Context) error { return t.Start(ctx) })); err != nil {
			return fmt.Errorf("run %T: %w", t, err)
		}
	}
	return nil
}

// composeModules runs every module's entry over the foundation. Each module is
// handed only what it owns and the foundation services it needs; what it asks
// of another module it reaches through that module's contract.
func (f *foundation) composeModules() {
	exitOnSetupError("wiring module", composeModule(f.mgr, f.moduleEnv(), f.wiringEntry()))
	exitOnSetupError("channels module", composeModule(f.mgr, f.moduleEnv(), f.channelsEntry()))
	// The five pure-spec kinds (D-11, part 4): no reconciler of their own
	// otherwise, so one small icon-only reconciler each, sharing iconSync
	// with every kind above for cross-kind fetch dedup.
	exitOnSetupError("icon-sync controllers", iconsync.SetupControllers(f.mgr, f.iconSync))
	entry, services := f.conversationsEntry()
	exitOnSetupError("conversations module", composeModule(f.mgr, f.moduleEnv(), entry))
	f.router = services().Router
	exitOnSetupError("coordination module", composeModule(f.mgr, f.moduleEnv(), f.coordinationEntry()))
	exitOnSetupError("runtimes module", composeModule(f.mgr, f.moduleEnv(), f.runtimesEntry()))
	exitOnSetupError("signals module", composeModule(f.mgr, f.moduleEnv(), f.signalsEntry()))
}

// wiringEntry is the wiring module (Pipeline, AgentCapability): validation-only
// reconcilers, plus the resolved-wiring query. Routing reads Ready pipelines at
// decision time. A bound claim is a workload sharing a runtime pod's claims
// (the placement rule), so it renders in CONVERSATIONS even though the
// Pipeline naming it is control-plane wiring.
func (f *foundation) wiringEntry() module.Entry {
	return wiring.Entry(wiring.Deps{
		Client:          f.mgr.GetClient(),
		Reader:          f.mgr.GetAPIReader(),
		Namespaces:      f.namespaces,
		IconSync:        f.iconSync,
		WorkspaceLayout: runtimes.WorkspaceLayoutProblem,
	})
}

// channelsEntry is the channels module (Channel, ChannelAdapter): the Served
// and workload reconcilers, the op queue's loop, and the get/ack/done delivery
// of an op to an adapter. Adapters are plugged in as CRs; the handler owns
// their Deployments (zero-RBAC SA, derived contract token, projected
// per-channel credentials — all kubelet-resolved, zero Secret API reads).
func (f *foundation) channelsEntry() module.Entry {
	return channels.Entry(channels.Deps{
		Client:        f.mgr.GetClient(),
		Reader:        f.mgr.GetAPIReader(),
		Scheme:        f.mgr.GetScheme(),
		Namespaces:    f.namespaces,
		Ops:           f.ops,
		Conversations: f.stores.Conversations,
		Runs:          f.stores.Runs,
		Blobs:         f.stores.Blobs,
		Inputs:        f.inputs,
		PipelineName: func(ctx context.Context, conv *state.ConversationRecord) string {
			if p := claimants.PipelineForConversation(ctx, f.mgr.GetAPIReader(), f.namespaces.Control, conv); p != nil {
				return p.Name
			}
			return ""
		},
		AdapterState: f.stores.AdapterState,
		Registry:     f.registry,
		IconSync:     f.iconSync,
		SchemaChecks: wiring.SchemaChecks(),
		Adapter: channels.Adapter{
			ManagerURL:  f.controlURL,
			MasterToken: f.adapterToken,
			// The identity an adapter naming none runs as. The CHART owns the name.
			FloorServiceAccount:   os.Getenv(adapterkit.FloorServiceAccountEnv),
			ConversationNamespace: f.namespaces.Conversations,
		},
	})
}

// conversationsEntry is the conversations module (Conversation): the reconciler
// with its admission gate and pools, the work a runtime pod claims and reports,
// the conversation verbs, the origination of a conversation from a signal and
// the members a Coordinator opens, the "conv" queue's consumer and the sweeps.
// What it asks of the modules around it is reached through their contracts.
func (f *foundation) conversationsEntry() (module.Entry, func() conversations.Services) {
	return conversations.EntryWithServices(conversations.Deps{
		Client:        f.mgr.GetClient(),
		Reader:        f.mgr.GetAPIReader(),
		Scheme:        f.mgr.GetScheme(),
		Namespaces:    f.namespaces,
		Conversations: f.stores.Conversations,
		Runs:          f.stores.Runs,
		Blobs:         f.stores.Blobs,
		Inputs:        f.inputs,
		Activity:      f.acts,
		Chat:          f.ops != nil,
		// Events REPORT; nothing reads them back. The module holds the recorder so
		// a pod that cannot start says so where an operator running
		// `kubectl describe conversation` is already looking.
		Recorder:               f.mgr.GetEventRecorderFor("agentops-conversation"),
		StorageBreaker:         f.breaker,
		MasterToken:            f.adapterToken,
		MaxActiveConversations: f.maxActive,
		MaxActiveMembers:       f.maxMembers,
		MaxQueued:              envIntNonNegative("MAX_QUEUED_CONVERSATIONS", 50),
		// Under nats a conversation is a record, not a Kubernetes object: an
		// owner reference to it points at nothing and the garbage collector
		// deletes the pod and ConfigMap the moment they are created. The orphan
		// sweep stands in for the collector.
		NoOwnerReference: f.backend == backendNats,
		// Pods and MCP ConfigMaps both render in CONVERSATIONS; a release from
		// before the split left ConfigMaps in CONTROL.
		LegacyConfigMapNamespaces: legacyConfigMapNamespaces(f.namespaces),
		// A runtime pod that never STARTS holds its slot until it is reaped.
		// Generous by default: it must clear a cold pull of a large runtime
		// image, because reaping a pod that was merely still pulling turns a
		// slow start into a restart loop that never completes one.
		RuntimeStartDeadline: envDurationOr("RUNTIME_START_DEADLINE", runtimes.DefaultStartDeadline),
		// Both OFF by default and independent: autoclose with autodelete off —
		// a lane that tidies itself and keeps its record — is the common
		// configuration, so enabling one must never imply the other.
		AutoCloseEnabled:    envBool("CONVERSATION_AUTOCLOSE_ENABLED"),
		AutoCloseIdleAge:    envDuration("CONVERSATION_AUTOCLOSE_IDLE_AGE"),
		AutoDeleteEnabled:   envBool("CONVERSATION_AUTODELETE_ENABLED"),
		AutoDeleteClosedAge: envDuration("CONVERSATION_AUTODELETE_CLOSED_AGE"),
		// The live-trace fan-out POST /work/trace forwards an accepted batch's
		// events to (runtime-trace design D3). Nil (tracing disabled, or a
		// test's own Deps) is handled by the handler itself.
		Trace: f.trace,
	})
}

// coordinationEntry is the coordination module (Coordinator): its
// validation-only reconciler, the coordinator verbs (invoke, the scoped close,
// escalate), the reads a coordinating agent makes of its own subtree, and the
// authentication of a caller. It originates no conversation itself — a member
// is opened through the conversations contract. It answers the SAME
// bootstrap-config question SnapshotFor resolves a member's claim against
// (member-workspace-sharing design D3).
func (f *foundation) coordinationEntry() module.Entry {
	return coordination.Entry(coordination.Deps{
		Client:          f.mgr.GetClient(),
		Reader:          f.mgr.GetAPIReader(),
		Namespaces:      f.namespaces,
		Conversations:   f.stores.Conversations,
		Inputs:          f.inputs,
		Activity:        f.acts,
		IconSync:        f.iconSync,
		WorkspaceClaim:  runtimes.WorkspaceClaim(f.runtimeConfig),
		WorkspaceLayout: runtimes.WorkspaceLayoutProblem,
		CapabilityRefs:  wiring.MissingCapabilityRefs,
		MasterToken:     f.adapterToken,
		Tokens: coordination.Tokens{
			Coordinator: func(coordinator, conversation string) string {
				return channels.DeriveCoordinatorToken(f.adapterToken, coordinator, conversation)
			},
			ChannelReader: func(channel string) string { return channels.DeriveChannelReaderToken(f.adapterToken, channel) },
		},
	})
}

// runtimesEntry is the runtimes module: the runtime pod's resolve, snapshot
// and build queries. It owns no record and attaches no trigger — the
// conversations it builds pods for are read through the store.
func (f *foundation) runtimesEntry() module.Entry {
	return runtimes.Entry(runtimes.Deps{
		Reader:        f.mgr.GetAPIReader(),
		Namespaces:    f.namespaces,
		Conversations: f.stores.Conversations,
		Runtime:       f.runtimeConfig,
		MasterToken:   f.adapterToken,
		Client:        f.mgr.GetClient(),
		Recorder:      f.mgr.GetEventRecorderFor("agentops-conversation"),
		Inputs:        f.inputs,
		// Paired with the chart's rbac.drainAware: the behaviour and the
		// ClusterRole that makes it possible ship together, or enabling it
		// alone would only produce forbidden loops in the log.
		DrainEnabled: envBool("DRAIN_AWARE"),
	})
}

// signalsEntry is the signals module: the SignalSource and SignalAdapter
// reconcilers, the Signal consumer pool and housekeeping (signal-persistence
// D-3, D-11), the /signal/inbound accept step and the in.signal queue's
// consumer. One consumer controller, so housekeeping and routing go through ONE
// work queue, and — like every reconciler here — it runs only while this
// process holds the Lease. The cooldown map is shared with the HTTP surface
// that reports on it.
func (f *foundation) signalsEntry() module.Entry {
	return signals.Entry(signals.Deps{
		Client:       f.mgr.GetClient(),
		Reader:       f.mgr.GetAPIReader(),
		Scheme:       f.mgr.GetScheme(),
		Namespaces:   f.namespaces,
		Collections:  f.signalCollections,
		AdapterState: f.stores.AdapterState,
		Activity:     f.acts,
		IconSync:     f.iconSync,
		Cooldowns:    f.cooldowns,
		SchemaChecks: wiring.SchemaChecks(),
		Identity:     f.replicaIdentity,
		// Chart values, never constants. Zero (unset, unparseable or
		// non-positive) falls back to each Default*; a bad duration also logs
		// a warning naming the variable (envDurationOr).
		Concurrency: envInt("SIGNAL_CONSUMER_CONCURRENCY", signals.DefaultConsumerConcurrency),
		Bounds: signals.Bounds{
			RetryDeadline: envDurationOr("SIGNAL_RETRY_DEADLINE", signals.DefaultRetryDeadline),
			MaxPerSource:  envInt("MAX_SIGNALS_PER_SOURCE", signals.DefaultMaxPerSource),
			TTLRouted:     envDurationOr("SIGNAL_TTL_ROUTED", signals.DefaultTTLRouted),
			TTLDropped:    envDurationOr("SIGNAL_TTL_DROPPED", signals.DefaultTTLDropped),
			TTLFailed:     envDurationOr("SIGNAL_TTL_FAILED", signals.DefaultTTLFailed),
		},
		Adapter: signals.Adapter{
			ManagerURL:  f.controlURL,
			MasterToken: f.adapterToken,
			DeriveToken: channels.DeriveSignalAdapterToken,
			// The identity an adapter naming none runs as. The CHART owns the name.
			FloorServiceAccount: os.Getenv(adapterkit.FloorServiceAccountEnv),
			// CONVERSATION_NAMESPACE (signal-adapter-lifecycle ADP-10): a literal
			// value, equal to POD_NAMESPACE in a single-namespace release. Channel
			// adapters get no such field — they carry no runtime-pod concern.
			ConversationNamespace: f.namespaces.Conversations,
		},
	})
}
