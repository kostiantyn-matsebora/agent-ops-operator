// The agentops manager: reconciles Conversations / AgentProfiles / Channels /
// SignalSources and serves the worker + ingest HTTP API. main reads the
// configuration, opens the foundation and composes the module entries
// (manager-modulith design D8).
package main

import (
	"os"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/cmd/manager/httpapi"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/metrics"
)

var scheme = runtime.NewScheme()

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(agentopsv1alpha1.AddToScheme(scheme))
}

// inClusterScheme is the scheme of the manager's own Service address, which
// never leaves the cluster network and terminates no TLS.
const inClusterScheme = "http"

// exitOnSetupError stops the process, naming the step, when a controller's
// setup failed.
func exitOnSetupError(step string, err error, keysAndValues ...any) {
	if err != nil {
		ctrl.Log.WithName("setup").Error(err, step, keysAndValues...)
		os.Exit(1)
	}
}

func main() {
	ctrl.SetLogger(zap.New(zap.UseDevMode(false)))
	setupLog := ctrl.Log.WithName("setup")

	f := openFoundation()
	f.composeModules()

	api := f.apiServer()
	exitOnSetupError("http api", f.mgr.Add(api))
	// The metric set observes the activity log and samples the same in-memory
	// state GET /status reports, into the registry already serving :9090. The
	// counters exist so alerting never depends on anyone having a browser open.
	collector := metrics.New(api.MetricsSample)
	collector.MustRegister()
	f.acts.AddObserver(collector)

	utilruntime.Must(f.mgr.AddHealthzCheck("healthz", healthz.Ping))
	utilruntime.Must(f.mgr.AddReadyzCheck("readyz", healthz.Ping))

	setupLog.Info("starting agentops manager", "controlNamespace", f.namespaces.Control, "conversationsNamespace", f.namespaces.Conversations)
	if err := f.mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "run")
		os.Exit(1)
	}
}

// apiServer builds the HTTP edge over the foundation and the conversations
// module's lifecycle service.
func (f *foundation) apiServer() *httpapi.Server {
	return &httpapi.Server{
		Client:        f.mgr.GetClient(),
		Reader:        f.mgr.GetAPIReader(),
		Conversations: f.stores.Conversations,
		Runs:          f.stores.Runs,
		Blobs:         f.stores.Blobs,
		Inputs:        f.inputs,
		Signals:       f.signalCollections.Signals,
		Icons:         f.stores.Icons,
		AdapterState:  f.stores.AdapterState,
		Namespaces:    f.namespaces,
		Addr:          env("API_ADDR", ":8080"),
		Ops:           f.ops,
		Router:        f.router,
		Cooldowns:     f.cooldowns,
		Activity:      f.acts,
		Version:       env("VERSION", "dev"),
		// The same bootstrap config the reconciler builds pods from: dispatch
		// asks it whether this deployment can carry conversation context.
		Runtime: f.runtimeConfig,
		// The backlog bound: the one capacity check that must live in ingest,
		// because the point is not to create the object at all.
		MaxQueuedConversations: envIntNonNegative("MAX_QUEUED_CONVERSATIONS", 50),
		StorageBreaker:         f.breaker,
		MaxActiveConversations: f.maxActive,
		MaxActiveMembers:       f.maxMembers,
		AdapterToken:           f.adapterToken,
		// /control-plane/*'s own dedicated secret — deliberately a distinct
		// env var from ADAPTER_TOKEN, never derived from it (design.md).
		ControlPlaneToken: os.Getenv("CONTROL_PLANE_TOKEN"),
		// /state/*'s non-adapter credential (design D-6) — housekeeping's
		// own, read from the kubelet-projected env only, never a Secret the
		// manager itself reads.
		StateReadToken: os.Getenv("STATE_READ_TOKEN"),
		// /command/*'s own fourth credential (conversation-commands design
		// D-a) — the console (and any other operator application) holds it,
		// read from the kubelet-projected env only.
		CommandToken: os.Getenv("COMMAND_TOKEN"),
		// durable-chat-ops-broker: the SAME identity the reconciler's claims
		// carry, so a replica that is not the current Lease holder rejects a
		// channel-ops poll (503) instead of answering from an OpQueue the
		// leader-gated reconciler never populated on this process.
		ReplicaIdentity: f.replicaIdentity,
		// async-command-bus (task 5.1): every accept handler's Submit side.
		Transport: f.bus,
		// The shared processors the foundation built and plugged; the HTTP
		// handlers register on them beside every module's.
		Commands: f.commands,
		Queries:  f.queries,
		// channel-output-only design D-f: the retired /channel/* routes and
		// wire contract 3 are served for one manager release, then refused.
		// Off by default (grace active) — an operator flips it once that
		// release has passed.
		RetiredRoutesGraceOver: envBool("CHANNEL_V3_GRACE_OVER"),
		// runtime-trace design D3/D5: the single-process fan-out POST
		// /work/trace feeds, and the scope check GET /channel/trace/stream
		// reads a subscriber's reach from.
		Trace:      f.trace,
		TraceReach: f.traceReach,
	}
}
