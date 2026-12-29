//go:build system

// Package system is the system pack: a real single-node cluster (k3s under
// k3d), the chart installed from the working tree with images built from the
// same commit, and assertions against the live cluster. Its subject is the
// SUBSTRATE — what envtest structurally cannot decide because it runs no
// kubelet, no scheduler, no CSI and no authorizer against real subjects.
//
// Behind the `system` build tag so `go test ./...` never provisions a cluster:
//
//	cd platform/manager && go test -tags system -timeout 40m ./test/system/
//
// Knobs (environment):
//
//	SYSTEM_CLUSTER        k3d cluster name (default agentops-e2e)
//	SYSTEM_REUSE=1        keep an existing cluster and leave it running afterwards
//	SYSTEM_SKIP_BUILD=1   images are already built and imported (with SYSTEM_REUSE)
//	SYSTEM_MANAGER_LOCAL_LIBS=1  build the manager against the working tree's lib/ modules
//	                      instead of the published tags (a lib change not yet released)
//	SYSTEM_ARTIFACT_DIR   where failure diagnostics are written (default $TMPDIR/agentops-e2e)
//	SYSTEM_TIER           smoke (default) or full — full adds the real-runtime lane
//	SYSTEM_BUDGET         wall-clock budget of the gating tier (default 18m)
//	SYSTEM_COVER=1        build the manager with -cover, and write system-coverage.out into
//	                      SYSTEM_ARTIFACT_DIR when the pack ends (cover.go)
//	SYSTEM_STATE_BACKEND  pins stateStore.backend for the WHOLE pack (task 5.7's
//	                      kube-fallback smoke run); empty leaves the chart's own
//	                      default (nats) untouched
//	CLAUDE_CODE_OAUTH_TOKEN  the real-runtime lane's credential; absent, the lane is SKIPPED
package system

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Namespace is the release namespace.
const Namespace = "agent-ops"

// ConversationsNamespace is the chart's own default
// (global.agentops.conversationNamespace, chart/values.yaml) that
// install.go's valuesYAML never overrides, so it is also what this pack's
// shared install actually renders: every runtime pod, its MCP ConfigMap,
// every persistence claim and every `rbac.runtime.serviceAccounts` entry
// land here now, never in Namespace (the release/control namespace every
// pre-existing lane in this package was written against).
const ConversationsNamespace = "agent-ops-conversations"

// Release is the helm release name.
const Release = "agentops"

var (
	env  *Env
	tier string
	// started stamps the gating tier's wall clock.
	started time.Time
)

// Env is everything a test needs: the cluster's client and the port-forwards.
type Env struct {
	Cluster *Cluster
	K       *Kube
	// Ports opened by port-forward, by service name.
	Manager  *Forward
	Console  *Forward // the console BACKEND, straight (svc/agentops-console-backend)
	Front    *Forward // the console FRONTEND, the single entry (svc/agentops-console)
	BotAPI   *Forward
	Adapter  map[string]*Forward
	Values   *InstallValues
	artifact string
}

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	tier = os.Getenv("SYSTEM_TIER")
	if tier == "" {
		tier = "smoke"
	}
	artifact := os.Getenv("SYSTEM_ARTIFACT_DIR")
	if artifact == "" {
		artifact = filepath.Join(os.TempDir(), "agentops-e2e")
	}
	_ = os.MkdirAll(artifact, 0o755)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	started = time.Now()
	cluster, err := EnsureCluster(ctx, clusterName(), os.Getenv("SYSTEM_REUSE") == "1")
	if err != nil {
		fmt.Fprintln(os.Stderr, "cluster:", err)
		return 1
	}
	code := 1
	defer func() {
		if code != 0 {
			cluster.Dump(artifact)
		}
		if os.Getenv("SYSTEM_REUSE") != "1" {
			cluster.Delete()
		}
	}()
	if coverEnabled() {
		bin, err := buildRenderer(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "coverage:", err)
			return 1
		}
		cluster.PostRenderer = bin
		if err := prepareCover(ctx, cluster); err != nil {
			fmt.Fprintln(os.Stderr, "coverage:", err)
			return 1
		}
	}
	if os.Getenv("SYSTEM_SKIP_BUILD") != "1" {
		if err := BuildAndImport(ctx, cluster, neededImages(tier)); err != nil {
			fmt.Fprintln(os.Stderr, "images:", err)
			return 1
		}
	}
	values := DefaultValues(tier)
	if err := Install(ctx, cluster, values); err != nil {
		fmt.Fprintln(os.Stderr, "install:", err)
		return 1
	}
	// A reused install's helm upgrade can roll the manager, whose hard anti-affinity
	// then leaves the new pod Pending on this one node and WaitReady never sees it
	// available: clear what blocks it first (the fresh install rolls nothing).
	if os.Getenv("SYSTEM_REUSE") == "1" {
		if err := restartManagerSchedulable(ctx, cluster); err != nil {
			fmt.Fprintln(os.Stderr, "reused install:", err)
			return 1
		}
	}
	k, err := NewKube(cluster.Kubeconfig, Namespace)
	if err != nil {
		fmt.Fprintln(os.Stderr, "client:", err)
		return 1
	}
	if err := WaitReady(ctx, k, values); err != nil {
		fmt.Fprintln(os.Stderr, "readiness:", err)
		return 1
	}
	if os.Getenv("SYSTEM_REUSE") == "1" {
		if err := resetReusedInstall(ctx, cluster, k); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	if err := SetupWiring(ctx, k); err != nil {
		fmt.Fprintln(os.Stderr, "wiring:", err)
		return 1
	}
	var envErr error
	if env, envErr = openHarnessEnv(cluster, k, values, artifact); envErr != nil {
		fmt.Fprintln(os.Stderr, envErr)
		return 1
	}
	code = m.Run()
	if coverEnabled() {
		// BEST EFFORT, NEVER THE PACK'S VERDICT: a run that could not collect leaves no
		// profile, and the testing station reads that as a collection failure.
		//
		// ITS OWN CONTEXT: `ctx` above is the SETUP budget (30 minutes), and a full pack runs for more than an
		// hour, so by now it has expired. Collecting on it failed every full run with "stop the manager:
		// context deadline exceeded" and wrote no profile, whatever state the cluster was in.
		collectCtx, collectCancel := context.WithTimeout(context.Background(), 15*time.Minute)
		if err := CollectCover(collectCtx, cluster, artifact); err != nil {
			fmt.Fprintln(os.Stderr, "coverage:", err)
		}
		collectCancel()
	}
	return enforceSmokeBudget(code)
}

// restartManagerSchedulable rolls the manager without the plain
// `rollout restart` deadlock: the chart runs 2 replicas with HARD pod
// anti-affinity, this pack's cluster has one node, so the new ReplicaSet's
// pods stay Pending behind the old ones ("1 out of 2 new replicas updated",
// the nightly full tier failing at setup). Same mechanics as
// forceManagerRollout (replicas_test.go), via kubectl since TestMain has no
// *testing.T: clear the affinity, bump a template annotation so a new
// ReplicaSet always exists, zero every ReplicaSet still carrying the old
// affinity, force-delete its pods and any Pending pod of the current one.
func restartManagerSchedulable(ctx context.Context, cluster *Cluster) error {
	kc := func(args ...string) (string, error) {
		return cluster.Kubectl(ctx, append([]string{"-n", Namespace}, args...)...)
	}
	patch := fmt.Sprintf(`{"spec":{"template":{"metadata":{"annotations":{"agentops.dev/system-test-restarted-at":%q}},"spec":{"affinity":null}}}}`,
		time.Now().UTC().Format(time.RFC3339Nano))
	if out, err := kc("patch", "deployment/agentops-manager", "--type=merge", "-p", patch); err != nil {
		return fmt.Errorf("manager restart patch: %w %s", err, out)
	}
	const sel = "app.kubernetes.io/name=agentops-manager"
	const rsFmt = `jsonpath={range .items[*]}{.metadata.name}|{.metadata.labels.pod-template-hash}|{.spec.template.spec.affinity.podAntiAffinity}{"\n"}{end}`
	var current string
	deadline := time.Now().Add(30 * time.Second)
	for current == "" && time.Now().Before(deadline) {
		out, _ := kc("get", "rs", "-l", sel, "-o", rsFmt)
		for _, line := range strings.Split(out, "\n") {
			f := strings.Split(strings.TrimSpace(line), "|")
			if len(f) < 3 {
				continue
			}
			if f[2] == "" {
				current = f[1]
				continue
			}
			_, _ = kc("scale", "rs/"+f[0], "--replicas=0")
			_, _ = kc("delete", "pods", "-l", "pod-template-hash="+f[1], "--grace-period=0", "--force", "--wait=false")
		}
		if current == "" {
			time.Sleep(2 * time.Second)
		}
	}
	if current != "" {
		// A pod that lost the first scheduling race sits in the scheduler's
		// backoff queue; a fresh pod object gets an ordinary attempt.
		out, _ := kc("get", "pods", "-l", "pod-template-hash="+current, "--field-selector=status.phase=Pending", "-o", "name")
		for _, p := range strings.Fields(out) {
			_, _ = kc("delete", p, "--grace-period=0", "--force", "--wait=false")
		}
	}
	// 8m, not 5m — forceManagerRollout (replicas_test.go) hit the same
	// deadline on a fresh cluster and measured both new pods landing
	// Running/Ready a little past 5m: cold image import plus container
	// start on a brand-new node, not the scheduling deadlock above. This
	// call runs on exactly that cluster, right after the full tier's own
	// fresh install, and #450 is the port never carrying that margin over.
	if out, err := kc("rollout", "status", "deployment/agentops-manager", "--timeout=8m"); err != nil {
		return fmt.Errorf("manager restart: %w %s", err, out)
	}
	return nil
}

// resetReusedInstall: a reused install carries the previous run's
// conversations and the manager's in-memory state — an open storage breaker,
// above all. Start from a clean manager, as a fresh cluster would.
func resetReusedInstall(ctx context.Context, cluster *Cluster, k *Kube) error {
	// Deleted conversations linger under their close-topics finalizer for up
	// to two minutes, and a signal with a lingering one's signature folds
	// into it. Wait until they are really gone.
	_, _ = cluster.Kubectl(ctx, "-n", ConversationsNamespace, "delete", "conversations", "--all", "--wait=false")
	deadline := time.Now().Add(4 * time.Minute)
	for time.Now().Before(deadline) {
		items, err := k.Conversations(ctx)
		if err == nil && len(items) == 0 {
			break
		}
		time.Sleep(3 * time.Second)
	}
	// rollout status waits for the OLD pod to be gone too, so the
	// port-forward below cannot latch onto a terminating one.
	if err := restartManagerSchedulable(ctx, cluster); err != nil {
		return err
	}
	// The restarted manager re-applies every adapter Deployment and their
	// pods roll shortly after — a port-forward opened before that lands on
	// a pod about to die. Roll them NOW, deliberately, and wait.
	out, _ := cluster.Kubectl(ctx, "-n", Namespace, "get", "deployments", "-l", "app.kubernetes.io/name in (agentops-adapter, agentops-signal-adapter)", "-o", "name")
	for _, d := range strings.Fields(out) {
		_, _ = cluster.Kubectl(ctx, "-n", Namespace, "rollout", "restart", d)
	}
	for _, d := range strings.Fields(out) {
		if out, err := cluster.Kubectl(ctx, "-n", Namespace, "rollout", "status", d, "--timeout=3m"); err != nil {
			return fmt.Errorf("adapter restart: %s %w %s", d, err, out)
		}
	}
	return nil
}

func openHarnessEnv(cluster *Cluster, k *Kube, values *InstallValues, artifact string) (*Env, error) {
	e := &Env{Cluster: cluster, K: k, Values: values, Adapter: map[string]*Forward{}, artifact: artifact}
	var err error
	if e.Manager, err = cluster.Forward(Namespace, "svc/agentops-manager", 8080); err != nil {
		return nil, fmt.Errorf("forward manager: %w", err)
	}
	// Conversations are read through /state, which both backends serve.
	k.StateURL, k.StateToken = e.Manager.URL(), values.AdapterToken
	// Close/delete through the manager's own cleanup now go over /command/*
	// (channel-output-only), which the adapter token does not open.
	k.CommandToken = values.CommandToken
	if e.Console, err = cluster.Forward(Namespace, "svc/agentops-console-backend", 8080); err != nil {
		return nil, fmt.Errorf("forward console: %w", err)
	}
	if e.Front, err = cluster.Forward(Namespace, "svc/agentops-console", 8080); err != nil {
		return nil, fmt.Errorf("forward console frontend: %w", err)
	}
	if e.BotAPI, err = cluster.Forward(Namespace, "svc/agentops-test-fake-bot-api", 8081); err != nil {
		return nil, fmt.Errorf("forward fake bot api: %w", err)
	}
	return e, nil
}

// enforceSmokeBudget is asserted for the gating tier only: growth must be
// visible rather than gradual, and the nightly pack is allowed to be slow.
//
// Lowered from 20m to 18m (#641): TestConsoleBackendAccountCannotWriteAndFrontendHoldsNoToken's
// exhaustive write-verb sweep, measured at 138s on manager-v0.70.0's 20m33s
// run, now samples one representative verb in this tier and saves roughly
// that much (console_edges_test.go). Per the #618 precedent this number is
// only ever lowered, never raised to accommodate a slower run.
func enforceSmokeBudget(code int) int {
	if tier != "smoke" {
		return code
	}
	budget := 18 * time.Minute
	if v := os.Getenv("SYSTEM_BUDGET"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			budget = d
		}
	}
	elapsed := time.Since(started)
	if elapsed > budget {
		fmt.Fprintf(os.Stderr, "WALL-CLOCK BUDGET EXCEEDED: the gating tier took %s, budget %s — move work to the full tier rather than slowing the gate\n", elapsed.Round(time.Second), budget)
		if code == 0 {
			code = 1
		}
		return code
	}
	fmt.Fprintf(os.Stderr, "gating tier took %s of its %s budget\n", elapsed.Round(time.Second), budget)
	return code
}

func clusterName() string {
	if n := os.Getenv("SYSTEM_CLUSTER"); n != "" {
		return n
	}
	return "agentops-e2e"
}

// requireEnv skips a test when the harness did not come up (TestMain already
// reported why), so each test fails for its own reason only.
func requireEnv(t *testing.T) *Env {
	t.Helper()
	if env == nil {
		t.Skip("the harness is not up")
	}
	t.Cleanup(func() {
		if t.Failed() {
			env.Cluster.Dump(filepath.Join(env.artifact, t.Name()))
		}
	})
	return env
}

// requireNats skips a test that exercises the nats state server when the run
// pins the whole pack to the kube fallback (SYSTEM_STATE_BACKEND=kube, task
// 5.7): there is no state server to delete, no budget to read and no import
// to wait for, so asserting one would fail a run that is correct.
func requireNats(t *testing.T) {
	t.Helper()
	if os.Getenv("SYSTEM_STATE_BACKEND") == "kube" {
		t.Skip("the run is pinned to the kube backend (SYSTEM_STATE_BACKEND=kube)")
	}
}

// requireKube skips a test that reaches into the kube backend's own storage,
// a SignalSource's status for instance, when the run is on the chart's default
// (nats). The behaviour such a lane proves is asserted for nats by a sibling.
func requireKube(t *testing.T) {
	t.Helper()
	if os.Getenv("SYSTEM_STATE_BACKEND") != "kube" {
		t.Skip("reaches into the kube backend's storage, run with SYSTEM_STATE_BACKEND=kube")
	}
}

// fullTier skips a test that belongs to the full pack when the gating tier
// runs, reporting it as skipped rather than failed.
func fullTier(t *testing.T) {
	t.Helper()
	if tier != "full" {
		t.Skip("full tier only (SYSTEM_TIER=full)")
	}
}
