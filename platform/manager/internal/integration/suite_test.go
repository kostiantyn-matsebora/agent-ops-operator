// Integration tests: real API server (envtest), no kubelet. Covers the
// conversation lifecycle: input -> runtime pod -> dispatch -> done -> prune,
// plus alert routing with id-equality routing and recurrence.
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals"
	signalstrigger "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/trigger"

	signalstore "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"errors"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/consumer"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/controller"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/kube"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/httpapi"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/runtimepod"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring"
)

var (
	k8sClient client.Client
	testEnv   *envtest.Environment
	scheme    = runtime.NewScheme()
	ns        = "default"

	// routingClient is a CACHE-BACKED client, mirroring production's
	// mgr.GetClient(): writes reach the API server directly, reads for
	// cached (typed) kinds come off the informer cache. Used for the Server
	// and Router instances the signal-routing/reopen/coordination tests
	// exercise; every other test keeps reading k8sClient directly.
	routingClient client.Client

	// stores is the kube backend's typed inventory over an UNCACHED client, as
	// production wires it (state-store design D-4): every Get carries the
	// revision its Update compares against, so a test never reads a stale one.
	stores state.Stores

	// signalCollections are the signals module's own collections over the same client.
	signalCollections signalstore.Collections

	// storeClient is the same WithWatch client `stores` was opened over,
	// package-level so a namespace-split test (namespacesplit_test.go) can
	// open a SECOND, independently-scoped backend against two genuinely
	// distinct namespaces without duplicating envtest's own cfg plumbing.
	storeClient client.WithWatch
)

// chartDir locates the chart from a test's working directory, which is this
// package's own directory.
//
// Named ONCE because six call sites counted the `..` segments by hand, and the
// day the manager moved from the repository root into platform/manager/ every
// one of them was wrong — with a failure that reads as a broken envtest rather
// than as a moved directory.
func chartDir(parts ...string) string {
	return filepath.Join(append([]string{"..", "..", "..", "..", "chart"}, parts...)...)
}

func TestMain(m *testing.M) {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(agentopsv1alpha1.AddToScheme(scheme))

	testEnv = &envtest.Environment{
		CRDDirectoryPaths:     []string{chartDir("crds")},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := testEnv.Start()
	if err != nil {
		panic(err)
	}
	k8sClient, err = client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		panic(err)
	}

	// The informer cache backing routingClient — started once for the whole
	// suite, exactly like a manager's own cache, and never stopped until
	// TestMain returns.
	routingCacheCtx, stopRoutingCache := context.WithCancel(context.Background())
	routingCache, err := cache.New(cfg, cache.Options{Scheme: scheme})
	if err != nil {
		panic(err)
	}
	go func() {
		if err := routingCache.Start(routingCacheCtx); err != nil && routingCacheCtx.Err() == nil {
			panic(err)
		}
	}()
	if !routingCache.WaitForCacheSync(routingCacheCtx) {
		panic("routing cache did not sync")
	}
	routingClient, err = client.New(cfg, client.Options{
		Scheme: scheme,
		Cache:  &client.CacheOptions{Reader: routingCache},
	})
	if err != nil {
		panic(err)
	}
	storeClient, err = client.NewWithWatch(cfg, client.Options{Scheme: scheme})
	if err != nil {
		panic(err)
	}
	backend, err := kube.OpenStores(storeClient, kernel.Namespaces{Control: ns, Conversations: ns})
	if err != nil {
		panic(err)
	}
	stores = backend.Stores
	signalCollections, _, err = signalstore.OpenKube(storeClient, kernel.Namespaces{Control: ns, Conversations: ns})
	if err != nil {
		panic(err)
	}

	code := m.Run()
	stopRoutingCache()
	_ = testEnv.Stop()
	os.Exit(code)
}

// testOps builds the channel plumbing against the envtest client; the queue's
// registry is empty, so every channel type behaves as adapter-served.
func testOps() *channelshandler.OpQueue {
	return &channelshandler.OpQueue{Conversations: stores.Conversations, Runs: stores.Runs, Registry: channelshandler.NewRegistry(), Transport: memory.Open()}
}

// testInputs is the conversations' input queue every harness component shares,
// over one in-process bus: a router submits, a server claims and a reconciler
// reads, as the one queue of a real manager. Conversation names are unique per
// test, so a shared bus keeps one test's inputs out of another's.
var testInputs = &inputqueue.Queue{Bus: memory.Open()}

func reconciler() *controller.ConversationReconciler {
	return reconcilerWithOps(nil) // chat disabled in lifecycle tests
}

// reconcilerWithOps: the shared reconciler for tests that are NOT about
// capacity. Its cap is deliberately far above anything they create — envtest
// runs no kubelet, so every pod an earlier test left behind is still Pending
// and still counts as live, and a small shared cap would silently park an
// unrelated test's conversation in Pending with no topic and no pod. Capacity
// behavior gets its own reconciler with an explicit cap (capacity_test.go).
func reconcilerWithOps(ops *channelshandler.OpQueue) *controller.ConversationReconciler {
	return reconcilerWithCap(ops, 100)
}

// reconcilerWithCap wires the conversations pool's own cap only. The members
// pool's cap is left far above anything a non-capacity test creates (100,
// the same margin reconcilerWithOps gives the conversations pool) — nothing
// here is testing member admission, so it must never pend one on this
// reconciler's zero value (separate-member-slot-pool).
func reconcilerWithCap(ops *channelshandler.OpQueue, conversationCap int) *controller.ConversationReconciler {
	return reconcilerWithPoolCaps(ops, conversationCap, 100)
}

// reconcilerWithPoolCaps wires BOTH independent pools' own caps
// (separate-member-slot-pool design D-1/D-2) — the capacity tests that are
// actually about the split (member pool admission, FIFO and eviction
// scoping) need control over both ceilings at once, which reconcilerWithCap's
// single parameter cannot express.
func reconcilerWithPoolCaps(ops *channelshandler.OpQueue, convCap, memberCap int) *controller.ConversationReconciler {
	return &controller.ConversationReconciler{
		Client:        k8sClient,
		Conversations: stores.Conversations, Runs: stores.Runs, Blobs: stores.Blobs, Inputs: testInputs, Namespaces: kernel.Namespaces{Control: ns, Conversations: ns},
		Scheme:                 scheme,
		MaxActiveConversations: convCap,
		MaxActiveMembers:       memberCap,
		Ops:                    ops,
		Runtime: runtimepod.Config{
			Image: "busybox:stub", ServiceAccount: "default",
			// left at the manager's default so the pod-env assertion below
			// pins the shipped value rather than a test-only one
			ControlURL: "http://manager:8080", IdleTTLMinutes: 1,
		},
	}
}

func apiServer() *httpapi.Server {
	srv, _ := apiServerWithActivity()
	return srv
}

// apiServerWithActivity wires the telemetry log through every emitting
// component, and hands it back for assertions. Plain apiServer() uses the same
// path — so every existing test also exercises emission, and a hop that panics
// or blocks fails a test about something else, which is where it should fail.
func apiServerWithActivity() (*httpapi.Server, *activity.Log) {
	acts := activity.New(512)
	rt := runtimepod.Config{ContextPVC: "test-context"}
	// async-command-bus task 6: built BEFORE ops (and handed to it below) so
	// OpQueue shares the exact same Transport the Server's own "conv" queue side
	// carries — see the Transport field's own comment further down for why a
	// fresh one per Server is the right model.
	bus := memory.Open()
	ops := &channelshandler.OpQueue{Conversations: stores.Conversations, Runs: stores.Runs, Registry: channelshandler.NewRegistry(), Activity: acts, Transport: bus}
	srv := &httpapi.Server{
		// routingClient mirrors production's mgr.GetClient(); Reader stays the
		// raw k8sClient, as production's mgr.GetAPIReader() does.
		Client: routingClient, Reader: k8sClient,
		Conversations: stores.Conversations, Runs: stores.Runs, Blobs: stores.Blobs, Inputs: testInputs, Signals: signalCollections.Signals,
		Icons:        stores.Icons,
		AdapterState: stores.AdapterState,
		// The wiring module's query, which the resolved route asks.
		Queries:    wiringQueries(),
		Namespaces: kernel.Namespaces{Control: ns, Conversations: ns},
		// A deployment that CAN carry context: continuity is now promised only
		// where the conversation resolved somewhere to keep it, so a fixture with
		// no context volume would (correctly) withhold every handle and make the
		// resume tests assert the wrong thing. It is the RELEASE DEFAULT here —
		// the bottom of the persistence chain — since no fixture route binds one.
		Runtime: rt,
		Ops:     ops,
		// The router carries the SAME runtime config, exactly as main.go wires
		// it: /exit reports whether a released conversation keeps its context,
		// and it must not answer that differently from dispatch.
		Router:                 &chat.Router{Client: routingClient, Reader: k8sClient, Conversations: stores.Conversations, Runs: stores.Runs, Blobs: stores.Blobs, Inputs: testInputs, Namespaces: kernel.Namespaces{Control: ns, Conversations: ns}, Ops: ops, Activity: acts, Runtime: rt},
		AdapterToken:           "test-adapter-token",
		CommandToken:           testCommandToken,
		Activity:               acts,
		Version:                "test",
		MaxActiveConversations: 5,
		// The consumer shares it, as in production: a fresh Server is a fresh
		// cooldown, which is how a test stands in for "outside the window".
		Cooldowns: signals.NewCooldownBook(),
		// A fresh, in-memory command bus (async-command-bus design D-1) —
		// never nats, these are fast in-process envtest tests. Every accept
		// handler in internal/httpapi (reopen, delete, reset-context,
		// channel-inbound, coordinate/close, coordinate/escalate) calls
		// s.Transport.Submit unconditionally, so this must never be nil here, exactly
		// as it is never nil in a real install. Fresh per Server, matching the
		// Cooldowns/Ops pattern above: a test standing in for "a restart"
		// builds a second apiServer() and gets a second, empty bus, which is
		// the right model for memory's own "tests and local development only"
		// backend.
		Transport: bus,
	}
	composeSignals(srv, routingClient, bus, acts)
	lastServer = srv
	return srv, acts
}

// lastServer is the most recently built API server. postSignal drives the
// consumer that goes with it: publication only stores a Signal, and routing is
// the leader's consumer pool — which a test with no manager running stands in
// for by reconciling the Signals a post created, synchronously.
var lastServer *httpapi.Server

// lastIngest is the in.signal consumer the signals module composed beside
// lastServer — what the leader's pool is in production.
var lastIngest module.Trigger

// composeSignals composes the signals module over the API server just built,
// as cmd/manager does: its accept handler on the server's command processor
// (so /signal/inbound reaches it), its consumer pool kept to drain the lane.
func composeSignals(srv *httpapi.Server, c client.Client, bus command.Transport, acts *activity.Log) {
	commands := command.NewProcessor(nil)
	command.Plug(commands).Transport(bus).Lane(command.QueueConversation).Apply()
	queries := srv.Queries
	srv.Commands = commands
	peerBridges{
		Reader: k8sClient, Conversations: stores.Conversations, Runs: stores.Runs, Blobs: stores.Blobs, Inputs: testInputs,
		Activity: acts, Runtime: srv.Runtime, MaxQueued: 50, Router: srv.Router, Ops: srv.Ops,
	}.register(commands, queries, ns)
	if _, err := channels.Entry(channels.Deps{
		Client: c, Reader: k8sClient, Scheme: scheme, Namespaces: srv.Namespaces, Ops: srv.Ops,
		Conversations: stores.Conversations, Runs: stores.Runs, Blobs: stores.Blobs, Inputs: testInputs, Registry: channelshandler.NewRegistry(),
	})(module.Env{Commands: commands, Queries: queries, Bus: bus}); err != nil {
		panic(err)
	}
	composeCoordination(srv, c, commands, queries)
	triggers, err := signals.Entry(signals.Deps{
		Client: c, Reader: k8sClient, Scheme: scheme, Namespaces: srv.Namespaces, Collections: signalCollections,
		Activity: acts, Cooldowns: srv.Cooldowns, Identity: "integration-replica",
	})(module.Env{Commands: commands, Queries: queries, Bus: bus})
	if err != nil {
		panic(err)
	}
	for _, tr := range triggers {
		if _, ok := tr.(*signalstrigger.Ingest); ok {
			lastIngest = tr
		}
	}
}

// composeCoordination composes the coordination module over the API server
// just built, as cmd/manager does: its verbs and queries on the shared
// processors (so /coordinate/* reaches them), the conversations contract it
// asks answered by the transitional bridge over the server's router.
func composeCoordination(srv *httpapi.Server, c client.Client, commands *command.Processor, queries *query.Processor) {
	bridge := &chat.CoordinationBridge{Router: srv.Router}
	if err := errors.Join(
		command.RegisterWithContext(commands, bridge.CreateMember),
		command.RegisterWithContext(commands, bridge.CloseConversation),
		command.RegisterWithContext(commands, bridge.AppendInput),
	); err != nil {
		panic(err)
	}
	if _, err := coordination.Entry(coordination.Deps{
		Client: c, Reader: k8sClient, Namespaces: srv.Namespaces, Conversations: stores.Conversations, Inputs: testInputs, Activity: srv.Activity,
		WorkspaceClaim:  runtimes.WorkspaceClaim(srv.Runtime),
		WorkspaceLayout: runtimes.WorkspaceLayoutProblem, CapabilityRefs: wiring.MissingCapabilityRefs,
		MasterToken: srv.AdapterToken,
		Tokens: coordination.Tokens{
			Coordinator:   func(co, conv string) string { return channelsdomain.DeriveCoordinatorToken(srv.AdapterToken, co, conv) },
			ChannelReader: func(ch string) string { return channelsdomain.DeriveChannelReaderToken(srv.AdapterToken, ch) },
		},
	})(module.Env{Commands: commands, Queries: queries, Bus: srv.Transport}); err != nil {
		panic(err)
	}
}

// pendingSignalRouteBefore is the signalNames() snapshot taken immediately
// before the most recent POST /signal/inbound, recorded by rawAdapterReq
// (channel_test.go) and postSignal (signaladapter_test.go) rather than
// consumed on the spot: since async-signal-ingest, accepting a signal no
// longer stores it (that now happens later, on whichever replica's
// consumer.Pool next claims the in.signal task), so there is nothing yet to
// route at accept time. drainIngestTasks reads this snapshot once it has
// actually drained the queue — the point at which the Signals a post implied
// finally exist — and clears it, calling consumeNewSignals(before) to stand
// in for the leader's SIGNAL ROUTING consumer exactly as it always did,
// just one hop later than it used to.
var pendingSignalRouteBefore map[string]bool

// drainConvTasks is the "conv" queue's own analogue of postSignal's own
// consumeNewSignals: an accept handler only ENQUEUES a task
// (postCommands, internal/httpapi/accept.go) — the work itself runs on
// whichever replica's consumer.Pool next claims it (the conversation processor's Dispatch), and no
// manager process runs in these tests to do that claiming. drainConvTasks
// stands in for that pool, running every task currently pending or scheduled
// on httpapi.ConversationQueue (and anything draining them enqueues in turn, e.g. a
// close cascade's own member tasks) to completion, against lastServer — the
// same API server whose Transport the test just posted to.
//
// Built on the REAL consumer.Pool (lib/cqrs-command/consumer), not a
// hand-rolled claim/handle/settle loop: Pool.settleOrFail's own mapping from
// a handler's returned error to the bus's recorded ErrorCode (consumer.
// WithCode's wrapped code vs. command.ParseErrorCode's fallback) is not
// reconstructable from outside the package (CodedError carries no exported
// accessor), so reusing the pool is what keeps a terminal code (forbidden,
// not_found, precondition_failed) going straight to Dead here exactly as it
// does in production, rather than silently falling back to a retryable
// internal and masking a slow, backoff-laden drain behind a wrong code.
//
// The wait is for the ACTUAL drained state (command.Transport.Stats showing no
// pending, running or scheduled task on the queue), polled rather than
// slept for a guessed duration — the one difference from a fixed sleep that
// keeps this deterministic: the pool runs in its own goroutine for exactly
// as long as there is work, and this call blocks until Stats says there is
// none, or the deadline fails the test loudly rather than hanging it.
func drainConvTasks(t *testing.T) {
	t.Helper()
	srv := lastServer
	if srv == nil || srv.Transport == nil {
		return // nothing was wired to enqueue onto — nothing to drain
	}
	pool, err := consumer.New(consumer.Config{
		Transport: srv.Transport, Queue: httpapi.ConversationQueue, Handler: srv.ConversationProcessor().Dispatch,
		Concurrency: 1, ConsumerID: "test-drain",
	})
	if err != nil {
		t.Fatalf("drainConvTasks: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = pool.Run(ctx)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		stats, err := srv.Transport.Stats(context.Background(), httpapi.ConversationQueue, command.KindDefault)
		if err != nil {
			cancel()
			<-done
			t.Fatalf("drainConvTasks: stats: %v", err)
		}
		if stats.Pending == 0 && stats.Running == 0 && stats.Scheduled == 0 {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatalf("drainConvTasks: conv queue did not drain within 10s: %+v", stats)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
}

// drainIngestTasks is the "in.signal" queue's own counterpart to
// drainConvTasks, mirroring its shape exactly (async-signal-ingest design
// D-1/D-5): handleSignalInbound (accept.go/publish.go) only ENQUEUES one
// ingest-signal task per admitted signal now — the store itself
// (HandleIngestSignalTask, ingesttask.go) runs later, on whichever
// replica's consumer.Pool next claims it, same as HandleConversationTask. No
// manager process runs in these tests to do that claiming, so
// drainIngestTasks stands in for it, running every task currently pending
// or scheduled on command.QueueSignal to completion against
// lastServer, then — once the queue has actually drained, the point at
// which the Signals a post implied finally exist — standing in for the
// leader's separate SIGNAL ROUTING consumer too, exactly as a plain 200
// used to trigger automatically before this change: see
// pendingSignalRouteBefore's own comment for why that hop moved here.
func drainIngestTasks(t *testing.T) {
	t.Helper()
	drainIngestTasksCtx(t.Context(), t)
}

func drainIngestTasksCtx(ctx context.Context, t *testing.T) {
	t.Helper()
	srv := lastServer
	if srv == nil || srv.Transport == nil {
		return // nothing was wired to enqueue onto — nothing to drain
	}
	ingest := lastIngest
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = ingest.Start(runCtx)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		stats, err := srv.Transport.Stats(ctx, command.QueueSignal, command.KindDefault)
		if err != nil {
			cancel()
			<-done
			t.Fatalf("drainIngestTasks: stats: %v", err)
		}
		if stats.Pending == 0 && stats.Running == 0 && stats.Scheduled == 0 {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatalf("drainIngestTasks: in.signal queue did not drain within 10s: %+v", stats)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if pendingSignalRouteBefore != nil {
		before := pendingSignalRouteBefore
		pendingSignalRouteBefore = nil
		consumeNewSignals(ctx, before)
	}
}

// acceptedTaskIDs decodes an accept handler's response body (acceptCommands's
// own {"invocationId","taskIds",...} shape, async-command-bus design D-9) and
// returns its taskIds — the handle a test needs to read one task's own
// outcome back (command.Transport.GetTask) once drainConvTasks has run it.
func acceptedTaskIDs(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	var out struct {
		TaskIDs []string `json:"taskIds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode accepted response: %v, body=%s", err, rec.Body.String())
	}
	return out.TaskIDs
}

func mkProfile(t *testing.T, name string) {
	t.Helper()
	p := &agentopsv1alpha1.AgentProfile{}
	p.Name, p.Namespace = name, ns
	p.Spec.Repository = &agentopsv1alpha1.RepositorySpec{URL: "https://example.com/repo.git", Ref: "main"}
	p.Spec.Agent = "tester"
	p.Spec.MaxTurns = 5
	// REQUIRED, no default — the API refuses a profile that omits it. `none`
	// keeps these fixtures about the thing they test rather than about prompts.
	p.Spec.OutputFormat = agentopsv1alpha1.OutputFormatNone
	if err := k8sClient.Create(context.Background(), p); err != nil {
		t.Fatal(err)
	}
}

func reconcile(t *testing.T, name string) {
	t.Helper()
	_, err := reconciler().Reconcile(context.Background(),
		ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: name}})
	if err != nil {
		t.Fatal(err)
	}
}

// conversationID reads a Conversation's own backend-minted UID off the real API
// server — the value a runtime pod is actually handed as CONVO_ID and polls
// /work and reports /work/done with, never the display Name a test fixture
// is addressed by (conversation-identity Decision 1/7).
func conversationID(t *testing.T, name string) string {
	t.Helper()
	var conv agentopsv1alpha1.Conversation
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, &conv); err != nil {
		t.Fatal(err)
	}
	return string(conv.UID)
}

// waitForRoutingCacheToObserve blocks until routingClient's informer cache has
// caught up to a write already confirmed by a direct (k8sClient) read — the
// resourceVersion the write itself returned. Bridges the cache's inherent
// watch-propagation lag behind a just-made write: a live cluster never needs
// this (a source's repeat arrives seconds-to-minutes later, long past any
// such lag), but a test that reposts immediately, through the SAME shared
// cache production equality-routing reads, otherwise races its own setup.
// obj is overwritten with the cache's view once observed — any client.Object
// named by Namespace/Name works, so one helper serves Conversation and
// SignalSource fixtures alike.
func waitForRoutingCacheToObserve(t *testing.T, obj client.Object, resourceVersion string) {
	t.Helper()
	want, err := strconv.ParseInt(resourceVersion, 10, 64)
	if err != nil {
		t.Fatalf("resourceVersion %q is not numeric: %v", resourceVersion, err)
	}
	key := types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.GetName()}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := routingClient.Get(context.Background(), key, obj); err == nil {
			if gotRV, err := strconv.ParseInt(obj.GetResourceVersion(), 10, 64); err == nil && gotRV >= want {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("routing cache never observed %s/%s at resourceVersion >= %s", key.Namespace, key.Name, resourceVersion)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// backdateCooldown rewrites a SignalSource's recorded cooldown entry for one
// initiationId to look EXPIRED — simulating "outside the source's cooldown
// window" without waiting out its real multi-hour default. A test cannot
// reach cooldownHours:0 through the typed client to sidestep this instead:
// omitempty drops a literal zero, and the CRD's own default re-applies 6.
// Also waits for the routing cache to observe the backdate, since a fresh
// apiServer()'s cooldown map recovers from exactly this field on first use.
func backdateCooldown(t *testing.T, sourceName, initiationID string) {
	t.Helper()
	ctx := context.Background()
	var src agentopsv1alpha1.SignalSource
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: sourceName}, &src); err != nil {
		t.Fatal(err)
	}
	hours := src.Spec.CooldownHours
	if hours <= 0 {
		hours = 6
	}
	patch := client.MergeFrom(src.DeepCopy())
	found := false
	for i := range src.Status.Cooldown {
		if src.Status.Cooldown[i].InitiationID == initiationID {
			src.Status.Cooldown[i].At = metav1.NewTime(time.Now().Add(-time.Duration(hours+1) * time.Hour))
			found = true
		}
	}
	if !found {
		t.Fatalf("no recorded cooldown entry for %q on signal source %s", initiationID, sourceName)
	}
	if err := k8sClient.Status().Patch(ctx, &src, patch); err != nil {
		t.Fatal(err)
	}
	waitForRoutingCacheToObserve(t, &src, src.ResourceVersion)
}

func TestConversationLifecycle(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-life")

	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "life-1", ns
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-life"}
	conv.Spec.Inputs = []agentopsv1alpha1.InputItem{{ID: "i1", Type: agentopsv1alpha1.InputTask, Payload: "do things"}}
	if err := k8sClient.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}

	// reconcile -> runtime pod created
	reconcile(t, "life-1")
	var pod corev1.Pod
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: kernel.PodName("life-1")}, &pod); err != nil {
		t.Fatalf("runtime pod not created: %v", err)
	}
	if pod.Spec.Containers[0].Image != "busybox:stub" {
		t.Fatalf("image: %s", pod.Spec.Containers[0].Image)
	}
	if len(pod.OwnerReferences) == 0 || pod.OwnerReferences[0].Kind != "Conversation" {
		t.Fatalf("ownerRef missing: %+v", pod.OwnerReferences)
	}

	// dispatch via /work -- convo= is the runtime's own CONVO_ID (the
	// Conversation's UID), never its Name (conversation-identity Decision
	// 1/7); a real pod never sends the Name here.
	srv := apiServer()
	req := httptest.NewRequest("GET", "/work?convo="+string(conv.UID)+"&pod="+pod.Name+"&wait=0", nil)
	rec := httptest.NewRecorder()
	srvStartMux(srv).ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("work: %d %s", rec.Code, rec.Body.String())
	}
	var unit struct {
		RunID      string `json:"runId"`
		PromptText string `json:"promptText"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &unit)
	if unit.RunID == "" || unit.PromptText == "" {
		t.Fatalf("unit: %s", rec.Body.String())
	}

	// second /work while inflight -> 204 (strictly serial)
	rec2 := httptest.NewRecorder()
	srvStartMux(srv).ServeHTTP(rec2, httptest.NewRequest("GET", "/work?convo="+string(conv.UID)+"&wait=0", nil))
	if rec2.Code != 204 {
		t.Fatalf("expected 204 while inflight, got %d", rec2.Code)
	}

	// done
	done, _ := json.Marshal(map[string]any{
		"convo": string(conv.UID), "runId": unit.RunID, "status": "succeeded",
		"sessionId": "sess-life", "result": "all good",
	})
	rec3 := httptest.NewRecorder()
	srvStartMux(srv).ServeHTTP(rec3, httptest.NewRequest("POST", "/work/done", bytes.NewReader(done)))
	if rec3.Code != 200 {
		t.Fatalf("done: %d %s", rec3.Code, rec3.Body.String())
	}

	var after agentopsv1alpha1.Conversation
	_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "life-1"}, &after)
	if after.ContextID() != "sess-life" || after.Status.Inflight != nil ||
		after.Status.Phase != agentopsv1alpha1.ConversationIdle || len(after.Status.Runs) != 1 {
		t.Fatalf("status after done: %+v", after.Status)
	}

	// reconcile prunes the processed input
	reconcile(t, "life-1")
	_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "life-1"}, &after)
	if len(after.Spec.Inputs) != 0 {
		t.Fatalf("processed input not pruned: %+v", after.Spec.Inputs)
	}
}

// TestSignalBatchSharingOneInitiationIDCombines pins id-equality routing's
// batch shape: several signals in ONE POST that share a single sender-minted
// initiationId (a sender's own aggregation, e.g. several readings under one
// incident) collapse to ONE conversation with ONE combined input — adopting
// that id as spec.correlationId, never a derived signature. A repeat of the
// SAME id outside cooldown lands on that same OPEN conversation as a
// recurrence.
func TestSignalBatchSharingOneInitiationIDCombines(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-alert")
	mkSignalSource(t, "am", "batch-sig-t", "")
	// pipeline-only wiring: the source routes via its claiming pipeline
	mkPipeline(t, "am-pipe", []string{"am"}, nil, "prof-alert")
	reconcilePipeline(t, "am-pipe")

	h := apiServer().Handler()
	labels := map[string]string{"alertgroup": "g", "alertname": "TestAlert", "namespace": "ha"}

	conv := postBatchAndFindCombinedConversation(t, ctx, h, labels)
	assertCooldownSuppressesDuplicateInitiationID(t, h, labels)
	assertRepeatOutsideCooldownBecomesRecurrence(t, ctx, conv)
}

// postBatchAndFindCombinedConversation posts two fresh signals sharing ONE
// initiationId in a single batch, which must open one conversation adopting
// that id, with one combined out-of-line input.
func postBatchAndFindCombinedConversation(t *testing.T, ctx context.Context, h http.Handler, labels map[string]string) *agentopsv1alpha1.Conversation {
	t.Helper()
	rec := postSignal(t, h, testMasterToken, "am", []map[string]any{
		{"initiationId": "batch-a", "labels": labels, "payload": "alert-a"},
		{"initiationId": "batch-a", "labels": labels, "payload": "alert-a2"},
	})
	if rec.Code != 202 || !strings.Contains(rec.Body.String(), `"queued":2`) {
		t.Fatalf("batch: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	var list agentopsv1alpha1.ConversationList
	_ = k8sClient.List(ctx, &list, client.InNamespace(ns))
	var conv *agentopsv1alpha1.Conversation
	for i := range list.Items {
		if list.Items[i].Spec.CorrelationID == "batch-a" {
			conv = &list.Items[i]
		}
	}
	if conv == nil {
		t.Fatal("alert conversation not created")
	}
	// Each message is its own Signal now: the first opens the conversation, and
	// the second — same source, same id, inside the one cooldown — is dropped
	// rather than combined into it.
	if len(conv.Spec.Inputs) != 1 || conv.Spec.Inputs[0].PayloadRef == nil {
		t.Fatalf("one input with payloadRef expected: %+v", conv.Spec.Inputs)
	}
	if n := droppedForCooldown(t, "batch-a"); n != 1 {
		t.Fatalf("the second message of the batch must be cooldown-dropped, got %d", n)
	}
	var ci agentopsv1alpha1.ConversationInput
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: conv.Spec.Inputs[0].PayloadRef.Name}, &ci); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ci.Spec.Payload, "alert-a") {
		t.Fatalf("payload expected: %q", ci.Spec.Payload)
	}
	return conv
}

func assertCooldownSuppressesDuplicateInitiationID(t *testing.T, h http.Handler, labels map[string]string) {
	t.Helper()
	rec := postSignal(t, h, testMasterToken, "am", []map[string]any{{"initiationId": "batch-a", "labels": labels}})
	if rec.Code != 202 {
		t.Fatalf("cooldown accept: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	if droppedForCooldown(t, "batch-a") < 2 {
		t.Fatalf("cooldown: %s", rec.Body.String())
	}
}

// assertRepeatOutsideCooldownBecomesRecurrence: once the conversation has a
// session, a repeat of its OWN initiationId — on a fresh process that has
// never suppressed it, standing in for "outside the source's cooldown" —
// lands as a recurrence on that SAME open conversation, never a duplicate
// one (signal-adapter-contract: "A repeated id lands on its open
// conversation").
func assertRepeatOutsideCooldownBecomesRecurrence(t *testing.T, ctx context.Context, conv *agentopsv1alpha1.Conversation) {
	t.Helper()
	patch := client.MergeFrom(conv.DeepCopy())
	conv.Status.SessionID = "sess-x"
	if err := k8sClient.Status().Patch(ctx, conv, patch); err != nil {
		t.Fatal(err)
	}
	waitForRoutingCacheToObserve(t, conv, conv.ResourceVersion)
	backdateCooldown(t, "am", "batch-a")
	h2 := apiServer().Handler()
	if rec := postSignal(t, h2, testMasterToken, "am", []map[string]any{{"initiationId": "batch-a"}}); rec.Code != 202 {
		t.Fatal("recurrence post")
	}
	drainIngestTasks(t)
	var list agentopsv1alpha1.ConversationList
	_ = k8sClient.List(ctx, &list, client.InNamespace(ns))
	count := 0
	for i := range list.Items {
		if list.Items[i].Spec.CorrelationID == "batch-a" {
			count++
			conv = &list.Items[i]
		}
	}
	if count != 1 {
		t.Fatalf("duplicate conversation created: %d for one correlationId", count)
	}
	_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: conv.Name}, conv)
	if len(conv.Spec.Inputs) != 2 || conv.Spec.Inputs[1].Type != agentopsv1alpha1.InputRecurrence {
		t.Fatalf("recurrence input expected: %+v", conv.Spec.Inputs)
	}
}

// srvStartMux returns the server's handler for in-process requests.
func srvStartMux(s *httpapi.Server) http.Handler {
	return s.Handler()
}

func TestAgentRuntimeSelection(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-rt")

	rt := &agentopsv1alpha1.AgentRuntime{}
	rt.Name, rt.Namespace = "custom-rt", ns
	rt.Spec.Image = "example/custom-agent:1.0"
	rt.Spec.Command = []string{"/agent-loop"}
	rt.Spec.IdleTTLMinutes = 42
	if err := k8sClient.Create(ctx, rt); err != nil {
		t.Fatal(err)
	}
	var prof agentopsv1alpha1.AgentProfile
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "prof-rt"}, &prof); err != nil {
		t.Fatal(err)
	}
	prof.Spec.RuntimeRef = &agentopsv1alpha1.ObjectRef{Name: "custom-rt"}
	if err := k8sClient.Update(ctx, &prof); err != nil {
		t.Fatal(err)
	}

	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "rt-1", ns
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-rt"}
	conv.Spec.Inputs = []agentopsv1alpha1.InputItem{{ID: "i1", Type: agentopsv1alpha1.InputTask, Payload: "x"}}
	if err := k8sClient.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}
	reconcile(t, "rt-1")

	var pod corev1.Pod
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: kernel.PodName("rt-1")}, &pod); err != nil {
		t.Fatalf("runtime pod: %v", err)
	}
	c := pod.Spec.Containers[0]
	if c.Image != "example/custom-agent:1.0" || len(c.Command) != 1 || c.Command[0] != "/agent-loop" {
		t.Fatalf("runtime not applied: image=%s command=%v", c.Image, c.Command)
	}
	ttlSeen := false
	for _, e := range c.Env {
		if e.Name == "RUNTIME_IDLE_TTL_M" && e.Value == "42" {
			ttlSeen = true
		}
	}
	if !ttlSeen {
		t.Fatalf("runtime TTL not applied: %+v", c.Env)
	}
}

// serveChannelDelivery answers a server's /channel/ops/{id}/ack and /done from
// the queue the server holds now, for a test that swaps it after the server was
// built: the channels module registered them over the queue it was given.
func serveChannelDelivery(srv *httpapi.Server) {
	commands := command.NewProcessor(nil)
	command.Plug(commands).Transport(srv.Transport).Lane(command.QueueConversation).Apply()
	srv.Commands = commands
	deliver := &channelshandler.Deliver{Queue: srv.Ops}
	if err := errors.Join(
		command.RegisterWithContext(commands, deliver.Acknowledge),
		command.RegisterWithContext(commands, deliver.Complete),
	); err != nil {
		panic(err)
	}
}

// inputsOf lists a conversation's inputs that have not been consumed: those a
// legacy record still carries, then those waiting on the input queue, as the
// console's /state read lists them.
func inputsOf(t *testing.T, conv *agentopsv1alpha1.Conversation) []agentopsv1alpha1.InputItem {
	t.Helper()
	return inputsOfCtx(context.Background(), t, conv)
}

// inputsOfCtx is inputsOf for a test that already holds a context.
func inputsOfCtx(ctx context.Context, t *testing.T, conv *agentopsv1alpha1.Conversation) []agentopsv1alpha1.InputItem {
	t.Helper()
	out := append([]agentopsv1alpha1.InputItem(nil), conv.Spec.Inputs...)
	waiting, err := testInputs.Waiting(ctx, conv.Name)
	if err != nil {
		t.Fatalf("read the input queue of %s: %v", conv.Name, err)
	}
	for i := range waiting {
		w := &waiting[i]
		item := agentopsv1alpha1.InputItem{
			ID: w.Item.ID, Type: agentopsv1alpha1.InputType(w.Item.Type), Payload: w.Item.Payload,
		}
		if w.Item.PayloadRef != "" {
			item.PayloadRef = &agentopsv1alpha1.ObjectRef{Name: string(w.Item.PayloadRef)}
		}
		if o := w.Item.Origin; o != nil {
			item.Origin = &agentopsv1alpha1.InputOrigin{
				Kind: agentopsv1alpha1.OriginKind(o.Kind), Name: o.Name, Entry: o.Entry, SignalKind: o.SignalKind, Sender: o.Sender,
			}
		}
		out = append(out, item)
	}
	return out
}

// blobPayload reads a queued input's out-of-line payload.
func blobPayload(t *testing.T, key string) string {
	t.Helper()
	blob, err := stores.Blobs.Get(context.Background(), state.Key(key))
	if err != nil {
		t.Fatalf("read payload %s: %v", key, err)
	}
	return blob.Payload
}
