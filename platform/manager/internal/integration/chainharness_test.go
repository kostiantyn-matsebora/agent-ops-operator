package integration

// A harness that runs the REAL conversation reconciler against the REAL NATS
// command bus (an in-process JetStream server) inside the envtest API server,
// with the pod lifecycle played by the test: nothing runs a kubelet, so a
// "pod" is the Pod object, and the input-consumer's calls (GET /work,
// POST /work/done) are made by hand over the manager's own HTTP handler.
//
// The rest of this suite runs on the memory bus, drives Reconcile by hand and
// never lets a feed wake the reconciler, so it cannot see a bug that lives in
// the gap between the bus and the record feed (conversation-inputs-on-convoy-
// queues tasks 5.3 and 5.4).
//
// The harness runs in its OWN namespace and swaps the suite's package-level
// `ns` and `stores` for the test's duration, so the suite's helpers (getConv,
// mkProfile, mkCapability, ...) address it, and the reconciler it starts never
// touches a conversation another test left behind. Tests of this suite never
// run in parallel.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr/funcr"
	natsserver "github.com/nats-io/nats-server/v2/server"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	ctrlcfg "sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	commandbusnats "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/nats"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/controller"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/httpapi"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/ingest"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namespace"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state/kube"
	natsstate "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state/nats"
)

const (
	// chainWait bounds every wait for something the reconciler or the bus must
	// do on its own. A hang here IS the failure under test, so it is short
	// enough to fail fast and long enough for a loaded CI runner.
	chainWait = 25 * time.Second
	// chainLease is the bus lease the harness uses: short, so a test that lets
	// a claim lapse does not wait the five-minute production default.
	chainLease = 3 * time.Second
)

var chainCounter atomic.Int64

// chainHarness is one running manager: the bus, the HTTP surface and the
// reconciler, in an isolated namespace.
type chainHarness struct {
	t   *testing.T
	ns  string
	bus *commandbusnats.Bus
	srv *httpapi.Server

	mu              sync.Mutex
	lastClaimSecond map[string]int64
}

// newChainNatsServer starts a single-node JetStream server in-process.
func newChainNatsServer(t *testing.T) *natsserver.Server {
	t.Helper()
	dir, err := os.MkdirTemp(os.Getenv("TMPDIR"), "agentops-chain-nats-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	srv, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dir,
		NoLog: true, NoSigs: true, DisableJetStreamBanner: true,
	})
	if err != nil {
		_ = os.RemoveAll(dir)
		t.Fatalf("nats server: %v", err)
	}
	srv.Start()
	if !srv.ReadyForConnections(10 * time.Second) {
		srv.Shutdown()
		_ = os.RemoveAll(dir)
		t.Fatal("test nats server never became ready")
	}
	t.Cleanup(func() {
		srv.Shutdown()
		srv.WaitForShutdown()
		_ = os.RemoveAll(dir)
	})
	return srv
}

// stateBackend names which state store holds the conversation records: the
// kube backend this suite runs on, or the nats backend a release installs by
// default. The two differ where it matters here: kube stores a timestamp at
// one-second resolution, nats at nanoseconds.
type stateBackend string

const (
	stateKube stateBackend = "kube"
	stateNats stateBackend = "nats"
)

// startChain builds the harness over backend. extra options narrow the bus (a
// test that needs a different attempt ceiling passes an inventory).
func startChain(t *testing.T, backend stateBackend, extra ...commandbusnats.Option) *chainHarness {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	name := fmt.Sprintf("chain-%d", chainCounter.Add(1))
	if err := k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}); err != nil {
		t.Fatalf("namespace %s: %v", name, err)
	}
	prevNS, prevStores, prevServer := ns, stores, lastServer
	natsSrv := newChainNatsServer(t)
	chainStores := openChainStores(ctx, t, backend, name, natsSrv.ClientURL())
	ns, stores, lastServer = name, chainStores, nil
	t.Cleanup(func() { ns, stores, lastServer = prevNS, prevStores, prevServer })

	conn, err := commandbusnats.Connect(commandbusnats.Config{URL: natsSrv.ClientURL(), Replicas: 1})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(conn.Close)
	opts := append([]commandbusnats.Option{
		commandbusnats.WithLeaseDuration(chainLease),
		commandbusnats.WithSweepInterval(500 * time.Millisecond),
	}, extra...)
	bus, err := commandbusnats.Open(ctx, conn, "chain", opts...)
	if err != nil {
		t.Fatalf("open bus: %v", err)
	}
	go bus.Run(ctx)

	ctrl.SetLogger(funcr.New(func(prefix, args string) { fmt.Fprintln(os.Stderr, "LOG", prefix, args) }, funcr.Options{}))
	h := &chainHarness{t: t, ns: name, bus: bus, lastClaimSecond: map[string]int64{}}
	h.srv = h.newServer()
	lastServer = h.srv
	h.startManager(ctx)
	return h
}

// openChainStores opens the state inventory of the chosen backend. The nats
// backend shares the harness's in-process server, scoped apart from the bus.
func openChainStores(ctx context.Context, t *testing.T, backend stateBackend, name, natsURL string) state.Stores {
	t.Helper()
	if backend == stateKube {
		kubeBackend, err := kube.OpenStores(storeClient, namespace.Namespaces{Control: name, Conversations: name})
		if err != nil {
			t.Fatalf("open kube stores: %v", err)
		}
		return kubeBackend.Stores
	}
	conn, err := natsstate.Connect(natsstate.Config{URL: natsURL, Replicas: 1})
	if err != nil {
		t.Fatalf("connect state store: %v", err)
	}
	t.Cleanup(conn.Close)
	natsBackend, err := natsstate.OpenStores(ctx, conn, name)
	if err != nil {
		t.Fatalf("open nats stores: %v", err)
	}
	go natsBackend.Run(ctx)
	return natsBackend.Stores
}

// newServer is apiServerWithActivity's twin over the harness's bus and the
// uncached client, so a handler never reads a stale object.
func (h *chainHarness) newServer() *httpapi.Server {
	acts := activity.New(512)
	rt := runtimepod.Config{ContextPVC: "test-context"}
	nsPair := namespace.Namespaces{Control: h.ns, Conversations: h.ns}
	ops := &chat.OpQueue{Conversations: stores.Conversations, Runs: stores.Runs, Registry: chat.NewRegistry(), Activity: acts, Bus: h.bus}
	return &httpapi.Server{
		Client: k8sClient, Reader: k8sClient,
		Conversations: stores.Conversations, Runs: stores.Runs, Blobs: stores.Blobs, Signals: stores.Signals,
		Icons: stores.Icons, AdapterState: stores.AdapterState,
		Namespaces: nsPair, Runtime: rt, Ops: ops,
		Router: &chat.Router{
			Client: k8sClient, Reader: k8sClient, Conversations: stores.Conversations, Runs: stores.Runs, Blobs: stores.Blobs,
			Namespaces: nsPair, Ops: ops, Activity: acts, Runtime: rt, Bus: h.bus,
		},
		AdapterToken: "test-adapter-token", CommandToken: testCommandToken,
		Activity: acts, Version: "test", MaxActiveConversations: 100,
		Cooldowns: ingest.NewCooldownBook(), Bus: h.bus,
	}
}

// startManager runs the real conversation reconciler, woken by the record feed
// and by pod events exactly as in production.
func (h *chainHarness) startManager(ctx context.Context) {
	t := h.t
	mgr, err := manager.New(testEnv.Config, manager.Options{
		Scheme:     scheme,
		Metrics:    metricsserver.Options{BindAddress: "0"},
		Cache:      cache.Options{DefaultNamespaces: map[string]cache.Config{h.ns: {}}},
		Controller: ctrlcfg.Controller{SkipNameValidation: ptrTo(true)},
	})
	if err != nil {
		t.Fatalf("manager: %v", err)
	}
	rec := &controller.ConversationReconciler{
		Client:        mgr.GetClient(),
		Conversations: stores.Conversations, Runs: stores.Runs, Blobs: stores.Blobs,
		Namespaces:             namespace.Namespaces{Control: h.ns, Conversations: h.ns},
		Scheme:                 scheme,
		MaxActiveConversations: 100, MaxActiveMembers: 100,
		Ops: h.srv.Ops, Router: h.srv.Router, Bus: h.bus,
		Runtime: runtimepod.Config{
			Image: "busybox:stub", ServiceAccount: "default", InputConsumerImage: "input-consumer:stub",
			ControlURL: "http://manager:8080", IdleTTLMinutes: 1,
		},
	}
	if err := rec.SetupWithManager(mgr); err != nil {
		t.Fatalf("setup conversation controller: %v", err)
	}
	mgrCtx, stopMgr := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := mgr.Start(mgrCtx); err != nil && mgrCtx.Err() == nil {
			t.Errorf("manager: %v", err)
		}
	}()
	// Registered after the namespace swap's restore, so it runs BEFORE it: no
	// reconcile is still running against a namespace the suite has moved off.
	t.Cleanup(func() {
		stopMgr()
		<-done
	})
}

func ptrTo[T any](v T) *T { return &v }

// podOf reads the conversation's runtime pod.
func (h *chainHarness) podOf(conv string) (*corev1.Pod, error) {
	var pod corev1.Pod
	err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: h.ns, Name: runtimepod.PodName(conv)}, &pod)
	if err != nil {
		return nil, err
	}
	return &pod, nil
}

// awaitNewPod waits for a runtime pod of conv whose UID is not `not` (a pod the
// test already ran), marks it Running and returns it. This is "the
// reconciler created a replacement pod on its own".
func (h *chainHarness) awaitNewPod(conv string, not types.UID) *corev1.Pod {
	h.t.Helper()
	deadline := time.Now().Add(chainWait)
	for time.Now().Before(deadline) {
		pod, err := h.podOf(conv)
		if err == nil && pod.UID != not && pod.DeletionTimestamp == nil {
			pod.Status.Phase = corev1.PodRunning
			err := k8sClient.Status().Update(context.Background(), pod)
			if err == nil {
				return pod
			}
			if !apierrors.IsConflict(err) && !apierrors.IsNotFound(err) {
				h.t.Fatalf("mark %s Running: %v", pod.Name, err)
			}
			continue // the reconciler touched the pod first: read it again
		}
		time.Sleep(50 * time.Millisecond)
	}
	h.t.Fatalf("no NEW runtime pod for %s within %s (previous pod uid %q): the reconciler never provisioned work that is waiting on the bus\n%s", conv, chainWait, not, h.diagnose(conv))
	return nil
}

// exitPod plays a pod that ends: Succeeded, the way an idle-TTL exit looks.
func (h *chainHarness) exitPod(conv string) {
	h.t.Helper()
	cur, err := h.podOf(conv)
	if err != nil {
		h.t.Fatalf("pod of %s: %v", conv, err)
	}
	cur.Status.Phase = corev1.PodSucceeded
	if err := k8sClient.Status().Update(context.Background(), cur); err != nil {
		h.t.Fatalf("mark %s Succeeded: %v", cur.Name, err)
	}
}

// call makes one authenticated request against the manager's handler.
func (h *chainHarness) call(method, path string, body any, token string) *httptest.ResponseRecorder {
	return adapterReq(h.srv, method, path, body, token)
}

// workUnit is the part of a work unit the chain tests read.
type workUnit struct {
	RunID      string `json:"runId"`
	PromptText string `json:"promptText"`
	LeaseMs    int    `json:"leaseMs"`
}

// claim is the input-consumer's GET /work for pod, as consumer pod.Name.
func (h *chainHarness) claim(conv *state.ConversationRecord, pod *corev1.Pod) workUnit {
	h.t.Helper()
	h.spaceRunIDs(conv.Name)
	deadline := time.Now().Add(chainWait)
	for time.Now().Before(deadline) {
		path := "/work?convo=" + conv.ID + "&pod=" + pod.Name + "&consumer=" + pod.Name + "&wait=1"
		rec := h.call("GET", path, nil, h.srv.AdapterToken)
		switch rec.Code {
		case 200:
			var u workUnit
			if err := json.Unmarshal(rec.Body.Bytes(), &u); err != nil || u.RunID == "" {
				h.t.Fatalf("work unit of %s: %v %s", conv.Name, err, rec.Body.String())
			}
			h.markDispatched(conv.Name)
			return u
		case 204:
		default:
			h.t.Fatalf("GET /work for %s: %d %s", conv.Name, rec.Code, rec.Body.String())
		}
	}
	h.t.Fatalf("GET /work for %s answered no unit within %s although the test expects an input", conv.Name, chainWait)
	return workUnit{}
}

// spaceRunIDs waits out the rest of the second a conversation's previous run
// was dispatched in. A run id is a one-second timestamp, and the report of a
// run whose id the conversation already recorded is judged a duplicate and
// dropped, so two runs of one conversation inside one second would read as one
// (a real run takes far longer than a second, a test with no model does not).
func (h *chainHarness) spaceRunIDs(conv string) {
	h.mu.Lock()
	last := h.lastClaimSecond[conv]
	h.mu.Unlock()
	if wait := time.Until(time.Unix(last+1, 0)); last != 0 && wait > 0 {
		time.Sleep(wait)
	}
}

// markDispatched records the second the unit just handed out was dispatched in.
func (h *chainHarness) markDispatched(conv string) {
	h.mu.Lock()
	h.lastClaimSecond[conv] = time.Now().Unix()
	h.mu.Unlock()
}

// done is the input-consumer's POST /work/done.
func (h *chainHarness) done(conv *state.ConversationRecord, unit workUnit, result string) {
	h.t.Helper()
	rec := h.call("POST", "/work/done", map[string]any{
		"convo": conv.ID, "runId": unit.RunID, "status": "succeeded", "result": result,
	}, h.srv.AdapterToken)
	if rec.Code != 200 {
		h.t.Fatalf("POST /work/done for %s: %d %s", conv.Name, rec.Code, rec.Body.String())
	}
}

// failed is the input-consumer's POST /work/failed.
func (h *chainHarness) failed(conv *state.ConversationRecord, pod *corev1.Pod, unit workUnit, reason string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.call("POST", "/work/failed", map[string]any{
		"convo": conv.ID, "runId": unit.RunID, "consumer": pod.Name, "reason": reason,
	}, h.srv.AdapterToken)
}

// invoke is a coordinator's agent calling the invoke verb, returning the new member's name.
func (h *chainHarness) invoke(coordinator string, caller *state.ConversationRecord, agent, task string) string {
	h.t.Helper()
	token := chat.DeriveCoordinatorToken(h.srv.AdapterToken, coordinator, caller.Name)
	rec := h.call("POST", "/coordinate/invoke", map[string]any{
		"conversation": caller.ID, "agent": agent, "task": task,
	}, token)
	return decodeCoordinateInvokeResponse(h.t, rec)["member"]
}

// get reads a conversation record by name, through the state store whichever
// backend holds it.
func (h *chainHarness) get(name string) *state.ConversationRecord {
	h.t.Helper()
	rec, _, err := stores.Conversations.Get(context.Background(), state.Key(name))
	if err != nil {
		h.t.Fatalf("read conversation %s: %v", name, err)
	}
	return &rec
}

// eventually polls cond until it holds or chainWait passes.
func (h *chainHarness) eventually(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(chainWait)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	h.t.Fatalf("timed out after %s waiting for: %s", chainWait, what)
}

// diagnose renders what a stuck conversation looks like from the record and
// from the bus, for a failure message.
func (h *chainHarness) diagnose(conv string) string {
	ctx := context.Background()
	var b strings.Builder
	rec, _, err := stores.Conversations.Get(ctx, state.Key(conv))
	if err != nil {
		fmt.Fprintf(&b, "record: %v\n", err)
	} else {
		fmt.Fprintf(&b, "record: phase=%s inflight=%+v runtimePod=%q lastActivity=%v\n", rec.Phase, rec.Inflight, rec.RuntimePod, rec.LastActivity)
	}
	if pod, perr := h.podOf(conv); perr != nil {
		fmt.Fprintf(&b, "pod: %v\n", perr)
	} else {
		fmt.Fprintf(&b, "pod: uid=%s phase=%s deleting=%v\n", pod.UID, pod.Status.Phase, pod.DeletionTimestamp != nil)
	}
	waiting, _ := convinput.Waiting(ctx, h.bus, conv)
	all, _ := convinput.All(ctx, h.bus, conv)
	dead, _ := convinput.Dead(ctx, h.bus, conv)
	stats, _ := h.bus.Stats(ctx, convinput.Queue, commandbus.KindDefault)
	fmt.Fprintf(&b, "bus: peek-visible=%d live-on-key=%d dead=%d queue-stats=%+v\n", len(waiting), len(all), len(dead), stats)
	for _, name := range []string{"chain-root", "member-sub", "member-leaf"} {
		runs, _ := stores.Runs.List(ctx, state.Key(name))
		for i := range runs {
			fmt.Fprintf(&b, "runs[%s]: id=%s status=%s routed=%v result=%q\n", name, runs[i].RunID, runs[i].Status, runs[i].RoutedToParent, runs[i].Result)
		}
	}
	return b.String()
}
