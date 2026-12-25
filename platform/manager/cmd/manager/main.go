// The agentops manager: reconciles Conversations / AgentProfiles / Channels /
// SignalSources and serves the worker + ingest HTTP API.
package main

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	commandnats "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command-nats"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/consumer"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/controller"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/adapterkit"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/cachescope"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconfetch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/metrics"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/httpapi"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/storagebreaker"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring"
)

var scheme = runtime.NewScheme()

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(agentopsv1alpha1.AddToScheme(scheme))
}

// inClusterScheme is the scheme of the manager's own Service address, which
// never leaves the cluster network and terminates no TLS.
const inClusterScheme = "http"

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil && v > 0 {
		return v
	}
	return def
}

// envIntNonNegative is envInt for a knob where zero is a real setting: an
// unparseable or negative value falls back to def, zero is kept.
func envIntNonNegative(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil && v >= 0 {
		return v
	}
	return def
}

// envBool reads an explicit opt-in. Anything that is not a recognised true
// value is false: both retention flags are destructive in their own way, so a
// typo must decline them rather than enable them.
func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "true", "1", "yes", "on":
		return true
	}
	return false
}

// envDuration reads a Go duration ("720h", "30m"). An unparseable or
// non-positive value yields zero, which every caller reads as "off".
func envDuration(key string) time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(os.Getenv(key)))
	if err != nil || d <= 0 {
		return 0
	}
	return d
}

// envDurationOr is envDuration for settings whose "off" is not zero. A start
// deadline of zero would reap every pod the instant it was created, so an
// unset or unparseable value must fall back to the default rather than to nil
// behaviour.
func envDurationOr(key string, def time.Duration) time.Duration {
	if d := envDuration(key); d > 0 {
		return d
	}
	if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
		warn("ignoring an unparseable or non-positive duration; using the default",
			"variable", key, "value", raw, "default", def.String())
	}
	return def
}

// warn logs a configuration warning before the manager's logger is
// necessarily configured. A variable so a test can observe it.
var warn = func(msg string, keysAndValues ...any) {
	ctrl.Log.WithName("setup").Info(msg, keysAndValues...)
}

// envSeconds reads a plain integer seconds value (chart values express a
// staleness bound in seconds, not as a Go duration string). Zero or unset
// means "use the caller's own default".
func envSeconds(key string) time.Duration {
	if v := envInt(key, 0); v > 0 {
		return time.Duration(v) * time.Second
	}
	return 0
}

// maxActiveConversations resolves the cap on simultaneously ACTIVE
// conversations (one holding a runtime pod), reporting whether the deprecated
// MAX_RUNTIMES spelling supplied it. The rename is deliberate: the number is
// read by people who think in conversations, and `maxRuntimes` next to
// AgentRuntime CRs reads as a limit on runtime KINDS. MAX_RUNTIMES is honored
// for one release when the new name is unset.
func maxActiveConversations() (n int, deprecated bool) {
	if v, err := strconv.Atoi(os.Getenv("MAX_ACTIVE_CONVERSATIONS")); err == nil && v > 0 {
		return v, false
	}
	if v, err := strconv.Atoi(os.Getenv("MAX_RUNTIMES")); err == nil && v > 0 {
		return v, true
	}
	return 5, false
}

// maxActiveMembers resolves the cap on simultaneously ACTIVE Coordinator
// members — a conversation an `invoke` created, CausedBy set — independent
// of maxActiveConversations (separate-member-slot-pool design D-5). Unset or
// invalid falls back to 5, exactly like the conversations pool. MAX_RUNTIMES,
// the conversations pool's own deprecated alias, never feeds this pool.
func maxActiveMembers() int {
	if v, err := strconv.Atoi(os.Getenv("MAX_ACTIVE_MEMBERS")); err == nil && v > 0 {
		return v
	}
	return 5
}

// bootstrapContextClaim is the release-wide context claim, the bottom of the
// persistence chain.
//
// A one-line function so there is a name to pin a test to, and so the deleted
// dual-read has a headstone: HOME_PVC is NOT read. Its concept moved to another
// CR, and an alias resolving to a field that is not on that object would be
// worse than the failure it hides.
func bootstrapContextClaim() string { return os.Getenv("CONTEXT_PVC") }

// commandFromEnv parses RUNTIME_COMMAND_JSON (e.g. ["sh","-c","..."]) — used to
// run a stub worker during shadow verification.
func commandFromEnv() []string {
	raw := os.Getenv("RUNTIME_COMMAND_JSON")
	if raw == "" {
		return nil
	}
	var cmd []string
	if err := json.Unmarshal([]byte(raw), &cmd); err != nil {
		return nil
	}
	return cmd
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

// exitOnSetupError stops the process, naming the step, when a controller's
// setup failed.
func exitOnSetupError(step string, err error) {
	if err != nil {
		ctrl.Log.WithName("setup").Error(err, step)
		os.Exit(1)
	}
}

// adapterTokenEnv names the master secret every adapter's contract token is
// derived from; the chart injects it, and it is read once in main.
const adapterTokenEnv = "ADAPTER_TOKEN" //nolint:gosec // env var name, not a credential

func main() {
	ctrl.SetLogger(zap.New(zap.UseDevMode(false)))
	setupLog := ctrl.Log.WithName("setup")

	// The namespace pair (split-conversation-namespace): CONVERSATION_NAMESPACE
	// defaults to NAMESPACE, so a single-namespace install resolves to two
	// equal strings and takes the exact same code path as the pair diverging —
	// nothing here or downstream ever branches on whether they differ.
	adapterToken := os.Getenv(adapterTokenEnv)
	namespaces := kernel.Resolve(env("NAMESPACE", "agent-ops"), os.Getenv("CONVERSATION_NAMESPACE"))

	// The state backend is validated before anything connects to a cluster: a
	// name this binary does not carry is a deployment mistake, and it must stop
	// the process with the name in the message rather than run on the wrong one.
	backend, err := stateBackendFromEnv()
	if err != nil {
		setupLog.Error(err, "state backend")
		os.Exit(1)
	}

	// The command bus's backend (async-command-bus design D-1) is resolved
	// and validated here too, before anything connects to a cluster: a name
	// this binary does not carry, or memory selected above one replica
	// (design D-13, task 4.4), is a deployment mistake that must stop the
	// process now, independent of STATE_BACKEND above — an install may run
	// the kube state store with the nats command bus, or the reverse.
	commandTransportBackend, err := commandnats.BackendFromEnv(managerReplicas())
	if err != nil {
		setupLog.Error(err, "command bus backend")
		os.Exit(1)
	}

	// This process's own identity. Fed to httpapi.Server.ReplicaIdentity
	// below, which is STILL live: leaderProxyMiddleware's isLeader() compares
	// it (prefix-matched) against the leader-election Lease's own
	// HolderIdentity to decide which replica answers an accept-step
	// endpoint. Also fed to ConversationReconciler.ReplicaIdentity, which is
	// NOT live any more (async-command-bus design D-11 retired the claim it
	// used to write) — see that field's own comment for why it stays wired
	// anyway. The hostname is the pod name in Kubernetes either way.
	replicaIdentity, err := os.Hostname()
	if err != nil {
		replicaIdentity = "unknown"
	}

	// Each kind is cached only in the namespace its Role grants — see
	// cachescope.Options.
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
	if err != nil {
		setupLog.Error(err, "manager")
		os.Exit(1)
	}

	stores, signalCollections, err := newStateStores(backend, mgr, namespaces)
	if err != nil {
		setupLog.Error(err, "state store", "backend", backend)
		os.Exit(1)
	}

	// Opening the command bus itself needs mgr, for the nats backend's
	// readiness check (task 4.3) — the backend name and the replica refusal
	// were already settled above, before mgr even existed. The returned Transport
	// is captured and handed to both the HTTP API (its accept handlers'
	// Submit side) and the "conv" queue's consumer.Pool (its own Claim/
	// Settle/Fail side, handed the conversation processor's Dispatch below) —
	// task 5's wiring. The "in.signal" queue carries no producer or
	// consumer yet: no accept handler in this change enqueues onto it — see
	// this change's hand-back report for why.
	bus, err := newCommandTransport(mgr, namespaces.Control)
	if err != nil {
		setupLog.Error(err, "command bus", "backend", commandTransportBackend)
		os.Exit(1)
	}
	// The shared command processor: main plugs the transport once. The HTTP
	// server and the reconcilers/sweeps register their handlers on it, and
	// their triggers Send/Post by contract.
	commands := command.NewProcessor(nil)
	command.Plug(commands).Transport(bus).Lane(command.QueueConversation).Apply()
	queries := query.NewProcessor()
	// Channel plumbing: built-in channel types register in-process providers
	// here; every other type is served by an external adapter consuming the op
	// queue over /channel/*. The manager reads no secrets — adapter auth
	// arrives via env (ADAPTER_TOKEN), transport credentials live adapter-side.
	// Per-hop telemetry: bounded, in-memory, lossy by design. Every emission
	// site feeds THIS log, and the log fans out to the Prometheus registry — one
	// instrumentation pass, two consumers, so the console's stream and the
	// cluster's charts cannot drift apart.
	acts := activity.New(envInt("ACTIVITY_BUFFER", activity.DefaultSize))

	registry := channels.NewRegistry()
	// async-command-bus task 6: OpQueue's own Enqueue*/Claim/Complete are now
	// thin wrappers over the SAME Transport the "conv" consumer.Pool below claims
	// from — Concurrency sizes OpQueue.Run's own in-process consumer.Pool(s)
	// (registered below), reusing the one knob every pool in this process
	// already shares.
	ops := channels.NewQueue(channels.QueueDeps{
		Conversations: stores.Conversations, Runs: stores.Runs, Registry: registry, Activity: acts,
		Transport: bus, Concurrency: consumer.ConcurrencyFromEnv(), ReceiptAdapters: command.ReceiptAdaptersFromEnv(),
		// One queue per Channel resource (design D-10): an adapter's poll drains the
		// queue of every Channel naming it. The informer cache answers which, so a
		// replica that has just restarted claims at once instead of waiting for the
		// bus feed to show it a channel. Wiring-only read: every Channel this
		// answers from is a control-plane CR.
		ChannelsFor: channelsForAdapter(mgr.GetClient(), namespaces.Control),
	})
	// The conversations' input queue: the durable convoy queue every input is
	// submitted to and every runtime pod's work is claimed from, over the same
	// bus as every other queue.
	inputs := &inputqueue.Queue{Bus: bus, Conversations: stores.Conversations}
	router := &chat.Router{Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Conversations: stores.Conversations, Runs: stores.Runs, Blobs: stores.Blobs, Inputs: inputs, Namespaces: namespaces, Ops: ops, Activity: acts}
	// CONTROL_URL keeps addressing the manager's own FQDN in the CONTROL
	// namespace always — a runtime pod dials out of the conversations
	// namespace to reach it, never the reverse.
	controlURL := env("CONTROL_URL", inClusterScheme+"://agentops-manager."+namespaces.Control+".svc.cluster.local:8080")

	// D-11's icon fetch: ICON_FETCH_ENABLED=false leaves iconSync nil, and
	// every reconciler below treats a nil *iconsync.Syncer as a no-op —
	// every reference then stays on its kind default, with no outbound
	// reach at all.
	var iconSync *iconsync.Syncer
	if envBool("ICON_FETCH_ENABLED") {
		timeout := envSeconds("ICON_FETCH_TIMEOUT_SECONDS")
		if timeout == 0 {
			timeout = iconfetch.DefaultTimeout
		}
		iconSync = iconsync.New(stores.Icons, iconfetch.Config{
			ServiceTemplate: env("ICON_FETCH_SERVICE_TEMPLATE", iconfetch.DefaultServiceTemplate),
			SizeCap:         int64(envInt("ICON_FETCH_SIZE_CAP_BYTES", int(iconfetch.DefaultSizeCap))),
			Timeout:         timeout,
		})
	}

	// The wiring module (Pipeline, AgentCapability): validation-only
	// reconcilers, plus the resolved-wiring query. Routing reads Ready
	// pipelines at decision time (pipeline-first, source-level fallback).
	// A bound claim is a workload sharing a runtime pod's claims (the
	// placement rule), so it renders in CONVERSATIONS even though the
	// Pipeline naming it is control-plane wiring.
	exitOnSetupError("wiring module", composeModule(mgr, module.Env{Commands: commands, Queries: queries, Bus: bus},
		wiring.Entry(wiring.Deps{
			Client:          mgr.GetClient(),
			Reader:          mgr.GetAPIReader(),
			Namespaces:      namespaces,
			IconSync:        iconSync,
			WorkspaceLayout: runtimes.WorkspaceLayoutProblem,
		})))

	// The channels module (Channel, ChannelAdapter): the Served and workload
	// reconcilers, the op queue's loop, and the get/ack/done delivery of an op
	// to an adapter. Adapters are plugged in as CRs; the handler owns their
	// Deployments (zero-RBAC SA, derived contract token, projected per-channel
	// credentials — all kubelet-resolved, zero Secret API reads).
	exitOnSetupError("channels module", composeModule(mgr, module.Env{Commands: commands, Queries: queries, Bus: bus},
		channels.Entry(channels.Deps{
			Client:        mgr.GetClient(),
			Reader:        mgr.GetAPIReader(),
			Scheme:        mgr.GetScheme(),
			Namespaces:    namespaces,
			Ops:           ops,
			Conversations: stores.Conversations,
			Runs:          stores.Runs,
			Blobs:         stores.Blobs,
			Inputs:        inputs,
			PipelineName: func(ctx context.Context, conv *state.ConversationRecord) string {
				if p := chat.PipelineForConversation(ctx, mgr.GetAPIReader(), namespaces.Control, conv); p != nil {
					return p.Name
				}
				return ""
			},
			AdapterState: stores.AdapterState,
			Registry:     registry,
			IconSync:     iconSync,
			SchemaChecks: wiring.SchemaChecks(),
			Adapter: channels.Adapter{
				ManagerURL:  controlURL,
				MasterToken: adapterToken,
				// The identity an adapter naming none runs as. The CHART owns the name.
				FloorServiceAccount:   os.Getenv(adapterkit.FloorServiceAccountEnv),
				ConversationNamespace: namespaces.Conversations,
			},
		})))

	// The five pure-spec kinds (D-11, part 4): no reconciler of their own
	// otherwise, so one small icon-only reconciler each, sharing iconSync
	// with every kind above for cross-kind fetch dedup.
	exitOnSetupError("icon-sync controllers", controller.SetupIconSyncControllers(mgr, iconSync))

	maxActive, deprecatedCap := maxActiveConversations()
	if deprecatedCap {
		setupLog.Info("MAX_RUNTIMES is deprecated and is removed after one release — "+
			"set MAX_ACTIVE_CONVERSATIONS (chart: maxActiveConversations) instead", "cap", maxActive)
	}
	// Independent of maxActive: a Coordinator member draws from its own pool,
	// never the conversations one (separate-member-slot-pool).
	maxMembers := maxActiveMembers()
	// ONE breaker, both edges. The HTTP API feeds it runs that could not reach
	// their context; the reconciler feeds it pods that could not attach their
	// volume. Two instances would be two judgements about whether storage is
	// down, disagreeing at the worst possible moment.
	breaker := storagebreaker.New()
	reconciler := &controller.ConversationReconciler{
		Client:                 mgr.GetClient(),
		Conversations:          stores.Conversations,
		Runs:                   stores.Runs,
		Blobs:                  stores.Blobs,
		Inputs:                 inputs,
		Namespaces:             namespaces,
		Scheme:                 mgr.GetScheme(),
		MaxActiveConversations: maxActive,
		MaxActiveMembers:       maxMembers,
		// Under nats a conversation is a record, not a Kubernetes object: an
		// owner reference to it points at nothing and the garbage collector
		// deletes the pod and ConfigMap the moment they are created.
		NoOwnerReference: backend == backendNats,
		// A runtime pod that never STARTS holds its slot until it is reaped.
		// Generous by default: it must clear a cold pull of a large runtime
		// image, because reaping a pod that was merely still pulling turns a
		// slow start into a restart loop that never completes one.
		RuntimeStartDeadline: envDurationOr("RUNTIME_START_DEADLINE", runtimes.DefaultStartDeadline),
		// Events REPORT; nothing reads them back. The reconciler holds the
		// recorder so a pod that cannot start says so where an operator running
		// `kubectl describe conversation` is already looking.
		Recorder:       mgr.GetEventRecorderFor("agentops-conversation"),
		StorageBreaker: breaker,
		MasterToken:    adapterToken,
		// The same log every other emission site feeds, so the runtime-start hop
		// lands in the console's sequence beside the ones around it.
		Activity: acts,
		// Paired with the chart's rbac.drainAware: the behaviour and the
		// ClusterRole that makes it possible ship together, or enabling it
		// alone would only produce forbidden loops in the log.
		DrainAware: envBool("DRAIN_AWARE"),
		Ops:        ops,
		// The timer closes through the SAME path /close does, which is why the
		// reconciler holds the router at all.
		Router: router,
		// Retired (async-command-bus design D-11): the claim ReplicaIdentity
		// used to let this reconciler write and reclaim is gone, and nothing
		// here reads it any more. Still wired because os.Hostname() above is
		// needed for httpapi.Server's OWN ReplicaIdentity regardless (the
		// still-live leader-proxy identity below) — removing it here would
		// save nothing. See ConversationReconciler.ReplicaIdentity's own
		// comment.
		ReplicaIdentity: replicaIdentity,
		// Retired along with ReplicaIdentity above (same D-11) — nothing
		// reads ConversationReconciler.ClaimStaleness any more. Still wired
		// from the chart's claimStalenessSeconds value because investigating
		// D-11's own text found no instruction to repurpose it (see
		// ClaimStaleness's own doc comment) — this env var and the chart
		// value behind it are now genuinely inert, left for a later change to
		// deprecate.
		ClaimStaleness: envSeconds("CLAIM_STALENESS_SECONDS"),
		// Both OFF by default and independent: autoclose with autodelete off —
		// a lane that tidies itself and keeps its record — is the common
		// configuration, so enabling one must never imply the other.
		AutoCloseEnabled:    envBool("CONVERSATION_AUTOCLOSE_ENABLED"),
		AutoCloseIdleAge:    envDuration("CONVERSATION_AUTOCLOSE_IDLE_AGE"),
		AutoDeleteEnabled:   envBool("CONVERSATION_AUTODELETE_ENABLED"),
		AutoDeleteClosedAge: envDuration("CONVERSATION_AUTODELETE_CLOSED_AGE"),
		Runtime: runtimes.Config{
			Image:          env("RUNTIME_IMAGE", ""),
			ServiceAccount: env("RUNTIME_SA", "agentops-runtime"),
			ControlURL:     controlURL,
			IdleTTLMinutes: envInt("RUNTIME_IDLE_TTL_M", 1),
			// THE RELEASE-WIDE CLAIMS, and the only place they enter the
			// manager. They are the bottom of the persistence chain — what a
			// route binding nothing resolves to — and they arrive here rather
			// than on an AgentRuntime because a runtime declares no volume.
			//
			// HOME_PVC is GONE, not dual-read. The field it aliased moved to
			// another CR entirely, so there is nothing on this side for an
			// alias to point at, and the chart and the manager ship together in
			// this release.
			ContextPVC:   bootstrapContextClaim(),
			WorkspacePVC: os.Getenv("WORKSPACE_PVC"),
			// NO nodeSelector. It pinned `node-role/app: "true"` — one
			// cluster's own label, shipped as every install's default, so a
			// runtime pod on any cluster that did not use that convention sat
			// Pending with "didn't match Pod's node affinity/selector" and the
			// conversation never left Queued.
			//
			// It was there because the runtime image was built amd64-only by a
			// hand-run `--platform` flag. Every image this project publishes is
			// multi-arch now, runtime-claude included, so the reason is gone
			// with it.
			//
			// An install that DOES want placement sets it, on the AgentRuntime
			// or through `runtime.nodeSelector` — which the chart already
			// defaults to empty, so this was the only thing putting it back.
			Command: commandFromEnv(),
			// The sidecar that keeps context durable when a runtime declares
			// contextSync. Release-wide, like the manager's own image: it
			// implements a contract rather than being a backend choice. Empty
			// disables sidecar mode outright, so a chart that has not been
			// upgraded cannot half-apply it.
			ContextSyncImage: env("CONTEXT_SYNC_IMAGE", ""),
			// Empty disables mediation outright, the same way an empty
			// CONTEXT_SYNC_IMAGE disables the sidecar: a redirect with no proxy
			// to answer it is a pod that reaches nothing.
			EgressProxyImage:     env("EGRESS_PROXY_IMAGE", ""),
			EgressInitImage:      env("EGRESS_INIT_IMAGE", ""),
			ContextLiveSizeLimit: env("CONTEXT_LIVE_SIZE_LIMIT", "4Gi"),
			// The workspace-sync init container's image (multi-repo-workspace
			// design D4). Empty disables the init container outright, same as
			// the two images above — the chart and the manager ship it in one
			// release, so an unset value means an install that has not upgraded.
			WorkspaceSyncImage: env("WORKSPACE_SYNC_IMAGE", ""),
		},
		Commands: commands,
	}
	// Assigned rather than passed at construction: the router is built before the
	// reconciler that owns this value, and copying the literal into both would be
	// two spellings of one fact. /exit uses it for exactly one question — whether
	// a released conversation keeps its context.
	router.Runtime = reconciler.Runtime
	reconciler.RegisterCommands()
	if err := reconciler.SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "conversation controller")
		os.Exit(1)
	}

	// The coordination module (Coordinator): its validation-only reconciler, the
	// coordinator verbs (invoke, the scoped close, escalate), the reads a
	// coordinating agent makes of its own subtree, and the authentication of a
	// caller. It originates no conversation itself — a member is opened through
	// the conversations contract, answered by the transitional bridge below until
	// the conversations module owns it. Built here, after reconciler.Runtime
	// exists, so it can answer the SAME bootstrap-config question SnapshotFor
	// resolves a member's claim against (member-workspace-sharing design D3: a
	// `shared` entry needs its own root to resolve a workspace claim).
	exitOnSetupError("coordination bridges", registerCoordinationBridges(commands, router))
	exitOnSetupError("coordination module", composeModule(mgr, module.Env{Commands: commands, Queries: queries, Bus: bus},
		coordination.Entry(coordination.Deps{
			Client:          mgr.GetClient(),
			Reader:          mgr.GetAPIReader(),
			Namespaces:      namespaces,
			Conversations:   stores.Conversations,
			Inputs:          inputs,
			Activity:        acts,
			IconSync:        iconSync,
			WorkspaceClaim:  runtimes.WorkspaceClaim(reconciler.Runtime),
			WorkspaceLayout: runtimes.WorkspaceLayoutProblem,
			CapabilityRefs:  wiring.MissingCapabilityRefs,
			MasterToken:     adapterToken,
			Tokens: coordination.Tokens{
				Coordinator: func(coordinator, conversation string) string {
					return channels.DeriveCoordinatorToken(adapterToken, coordinator, conversation)
				},
				ChannelReader: func(channel string) string { return channels.DeriveChannelReaderToken(adapterToken, channel) },
			},
		})))

	// The runtimes module: the runtime pod's resolve, snapshot and build queries.
	// It owns no record and attaches no trigger — the conversations it builds
	// pods for are read through the store. The conversation reconciler above
	// still calls the pod builder directly until the conversations module moves.
	exitOnSetupError("runtimes module", composeModule(mgr, module.Env{Commands: commands, Queries: queries, Bus: bus},
		runtimes.Entry(runtimes.Deps{
			Reader:        mgr.GetAPIReader(),
			Namespaces:    namespaces,
			Conversations: stores.Conversations,
			Runtime:       reconciler.Runtime,
			MasterToken:   adapterToken,
		})))

	// With no owner reference for the garbage collector to follow, a runtime
	// pod or MCP ConfigMap whose record is gone is removed by this sweep.
	if backend == backendNats {
		sweeper := &controller.OrphanSweeper{
			Client:        mgr.GetClient(),
			Conversations: stores.Conversations,
			// Pods and MCP ConfigMaps both render in CONVERSATIONS.
			Namespace: namespaces.Conversations,
			// A release from before the split left ConfigMaps in CONTROL.
			LegacyConfigMapNamespaces: legacyConfigMapNamespaces(namespaces),
			Commands:                  commands,
		}
		sweeper.RegisterCommands()
		if err = mgr.Add(sweeper); err != nil {
			setupLog.Error(err, "orphan sweeper")
			os.Exit(1)
		}
	}

	// A release before the input queue left inputs on conversation records, and
	// a replica of it appends there during a rollout: this leader sweep, on a
	// timer, moves them onto the queue (conversation-inputs-on-convoy-queues D11).
	inputMigration := &controller.InputMigrationSweeper{
		Conversations: stores.Conversations, Inputs: inputs, Blobs: stores.Blobs, Commands: commands,
	}
	inputMigration.RegisterCommands()
	if err = mgr.Add(inputMigration); err != nil {
		setupLog.Error(err, "input migration sweeper")
		os.Exit(1)
	}

	// The signals module: the SignalSource and SignalAdapter reconcilers, the
	// Signal consumer pool and housekeeping (signal-persistence D-3, D-11), the
	// /signal/inbound accept step and the in.signal queue's consumer. One
	// consumer controller, so housekeeping and routing go through ONE work
	// queue, and — like every reconciler here — it runs only while this process
	// holds the Lease. The cooldown map is shared with the HTTP surface that
	// reports on it. What it asks of the modules around it — claims, the
	// backlog, an origination, a notice — is answered by the transitional
	// bridges below, over the existing code, until those modules own it.
	cooldowns := signals.NewCooldownBook()
	exitOnSetupError("signal bridges", registerSignalBridges(commands, queries, signalBridgeDeps{
		Reader: mgr.GetAPIReader(), Namespaces: namespaces, Conversations: stores.Conversations, Runs: stores.Runs,
		Blobs: stores.Blobs, Inputs: inputs, Activity: acts, Runtime: reconciler.Runtime,
		MaxQueued: envIntNonNegative("MAX_QUEUED_CONVERSATIONS", 50), Router: router, Ops: ops,
	}))
	exitOnSetupError("signals module", composeModule(mgr, module.Env{Commands: commands, Queries: queries, Bus: bus},
		signals.Entry(signals.Deps{
			Client:       mgr.GetClient(),
			Reader:       mgr.GetAPIReader(),
			Scheme:       mgr.GetScheme(),
			Namespaces:   namespaces,
			Collections:  signalCollections,
			AdapterState: stores.AdapterState,
			Activity:     acts,
			IconSync:     iconSync,
			Cooldowns:    cooldowns,
			SchemaChecks: wiring.SchemaChecks(),
			Identity:     replicaIdentity,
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
				ManagerURL:  controlURL,
				MasterToken: adapterToken,
				DeriveToken: channels.DeriveSignalAdapterToken,
				// The identity an adapter naming none runs as. The CHART owns the name.
				FloorServiceAccount: os.Getenv(adapterkit.FloorServiceAccountEnv),
				// CONVERSATION_NAMESPACE (signal-adapter-lifecycle ADP-10): a literal
				// value, equal to POD_NAMESPACE in a single-namespace release. Channel
				// adapters get no such field — they carry no runtime-pod concern.
				ConversationNamespace: namespaces.Conversations,
			},
		})))

	api := &httpapi.Server{
		Client:        mgr.GetClient(),
		Reader:        mgr.GetAPIReader(),
		Conversations: stores.Conversations,
		Runs:          stores.Runs,
		Blobs:         stores.Blobs,
		Inputs:        inputs,
		Signals:       signalCollections.Signals,
		Icons:         stores.Icons,
		AdapterState:  stores.AdapterState,
		Namespaces:    namespaces,
		Addr:          env("API_ADDR", ":8080"),
		Ops:           ops,
		Router:        router,
		Cooldowns:     cooldowns,
		Activity:      acts,
		Version:       env("VERSION", "dev"),
		// The same bootstrap config the reconciler builds pods from: dispatch
		// asks it whether this deployment can carry conversation context.
		Runtime: reconciler.Runtime,
		// The backlog bound: the one capacity check that must live in ingest,
		// because the point is not to create the object at all.
		MaxQueuedConversations: envIntNonNegative("MAX_QUEUED_CONVERSATIONS", 50),
		StorageBreaker:         breaker,
		MaxActiveConversations: maxActive,
		MaxActiveMembers:       maxMembers,
		AdapterToken:           adapterToken,
		// /control-plane/*'s own dedicated secret — deliberately a distinct
		// env var from ADAPTER_TOKEN, never derived from it (design.md).
		ControlPlaneToken: os.Getenv("CONTROL_PLANE_TOKEN"),
		// /state/*'s non-adapter credential (design D-6) — housekeeping's
		// own, read from the kubelet-projected env only, never a Secret the
		// manager itself reads.
		StateReadToken: os.Getenv("STATE_READ_TOKEN"),
		// /command/*'s own fourth credential (conversation-commands design
		// D-a) — the console (and any other operator application) holds it,
		// read from the kubelet-projected env only, never a Secret the
		// manager itself reads.
		CommandToken: os.Getenv("COMMAND_TOKEN"),
		// durable-chat-ops-broker: the SAME identity the reconciler's claims
		// carry, so a replica that is not the current Lease holder rejects a
		// channel-ops poll (503) instead of answering from an OpQueue the
		// leader-gated reconciler never populated on this process.
		ReplicaIdentity: replicaIdentity,
		// async-command-bus (task 5.1): every accept handler's Submit side,
		// and the conversation processor's Dispatch below is the "conv" queue's
		// own consumer.Pool Handler.
		Transport: bus,
		// The shared processors main built and plugged; ensureCommands registers
		// the HTTP handlers on them, the reconcilers/sweeps register theirs too.
		Commands: commands,
		Queries:  queries,
		// channel-output-only design D-f: the retired /channel/* routes and
		// wire contract 3 are served for one manager release, then refused.
		// Off by default (grace active) — an operator flips it once that
		// release has passed.
		RetiredRoutesGraceOver: envBool("CHANNEL_V3_GRACE_OVER"),
	}
	exitOnSetupError("http api", mgr.Add(api))
	// Register the conversation commands on the shared processor NOW, before
	// the manager starts: the reconciler's auto-close posts them and the "conv"
	// pool below dispatches them, and neither waits for the HTTP routes to be
	// built.
	conversationCommands := api.ConversationProcessor()

	// The "conv" queue's consumer.Pool (async-command-bus task 5.1-5.3/5.5/
	// 5.6): runs on EVERY replica, never gated on the leader-election Lease
	// the chat/signal reconcilers still use — that is the whole point of
	// moving this work off a leader-only path. Concurrency is the one knob
	// commandTransportConsumerConcurrency already resolves for every pool this
	// process runs (cmd/manager/command.go, task 4.2's own wiring,
	// unused until now).
	convPool, err := consumer.New(consumer.Config{
		Transport: bus, Queue: httpapi.ConversationQueue, Handler: conversationCommands.Dispatch,
		Concurrency: consumer.ConcurrencyFromEnv(), HandlerTimeout: consumer.HandlerTimeoutFromEnv(),
	})
	if err != nil {
		setupLog.Error(err, "conv task consumer")
		os.Exit(1)
	}
	exitOnSetupError("conv task consumer", mgr.Add(manager.RunnableFunc(convPool.Run)))

	// The metric set observes the activity log and samples the same in-memory
	// state GET /status reports, into the registry already serving :9090. The
	// counters exist so alerting never depends on anyone having a browser open.
	collector := metrics.New(api.MetricsSample)
	collector.MustRegister()
	acts.AddObserver(collector)

	utilruntime.Must(mgr.AddHealthzCheck("healthz", healthz.Ping))
	utilruntime.Must(mgr.AddReadyzCheck("readyz", healthz.Ping))

	setupLog.Info("starting agentops manager", "controlNamespace", namespaces.Control, "conversationsNamespace", namespaces.Conversations)
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "run")
		os.Exit(1)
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
