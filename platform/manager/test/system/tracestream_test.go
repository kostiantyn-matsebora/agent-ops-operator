//go:build system

package system

// Section 6 (runtime-trace, task 6.1) — the trace fan-out this change ships
// is single-process and in-memory (internal/foundation/tracehub.Hub's own
// doc comment: "lives here ... rather than in either module"). Both
// POST /work/trace and GET /channel/trace/stream are deliberately left OFF
// leaderExempt (cmd/manager/httpapi/server_auth.go), so neither is a
// per-route exception — both go through the SAME generalized leader-proxy
// middleware (design D3: "Both routes go through the leader proxy, so they
// meet in one process") that invariants.md's "Every route is a dumb proxy
// on a non-leader" row already describes for most of the surface. What only
// a real cluster proves is that this actually still holds for a BRAND NEW
// route: that the manager's own ingress rule on 8080 (gotchas.md's
// "Replica scaling" table — fixed once for /channel/ops and /activity*, and
// load-bearing because it is a NetworkPolicy allow-list admitting a
// traffic pattern, "a component calling its own kind", that nothing else
// needed until that fix) is NOT a per-route rule and so already covers this
// one, and that a subscriber connected to a manager replica that never
// touches the hub still sees a batch a stub runtime pod posted to a
// DIFFERENT replica.
//
// Costly — on top of scaleManagerReplicas' own rollout (replicas_test.go),
// this flips the NetworkPolicy on for the whole install (restarting the
// manager again) — so this is FULL TIER ONLY, same cost class as
// TestSplitNetworkPolicyEnforcedRuntimePodAcceptsNoIngress
// (namespace_split_test.go), whose own doc comment this one leans on for why
// a chart-render test cannot stand in for a real CNI's enforcement.

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// TestTraceStreamReachesASubscriberAcrossReplicasAndTheNetworkPolicy drives
// a REAL stub runtime pod's own POST /work/trace (test/stubruntime's `trace`
// directive, extended for this task) and a GET /channel/trace/stream
// subscriber FORCED onto a manager replica that is never the leader — so
// every byte either side exchanges with the hub crosses the leader-proxy's
// own pod-to-pod dial (leaderProxyTarget, status.go), which the
// NetworkPolicy this test turns on must actually admit.
func TestTraceStreamReachesASubscriberAcrossReplicasAndTheNetworkPolicy(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()

	// Registered BEFORE the risky upgrade, per gotchas.md: a t.Fatal on the
	// way down must not leave the shared install's NetworkPolicy stuck on
	// for every later lane in this run.
	t.Cleanup(func() {
		if err := e.UpgradeManager(context.Background()); err != nil {
			t.Errorf("restoring the install with the NetworkPolicy back off: %v", err)
		}
	})
	if err := e.UpgradeManager(ctx, "global.agentops.networkPolicy.enabled=true"); err != nil {
		t.Fatalf("enabling the NetworkPolicy: %v", err)
	}

	// scaleManagerReplicas (replicas_test.go) registers its own restoring
	// cleanup and clears the hard anti-affinity this one-node cluster needs
	// cleared before a second manager pod can ever schedule, Ready, at all.
	scaleManagerReplicas(t, ctx, e, 2)
	assertManagerRunsAtLeastNReadyReplicas(t, ctx, e, 2)

	nonLeader := nonLeaderReadyManagerPod(ctx, t, e)
	sub, err := e.Cluster.Forward(Namespace, "pod/"+nonLeader, 8080)
	if err != nil {
		t.Fatalf("forwarding directly to the non-leader replica %s: %v", nonLeader, err)
	}
	t.Cleanup(sub.Stop)

	stamp := strconv.FormatInt(time.Now().UnixNano(), 10)
	marker := "trace-" + stamp
	srcName := "e2e-trace-" + stamp
	mustCreate(t, e.K, source(srcName, "e2e", nil))
	p := pipeline("e2e-trace-"+stamp, ProfileStub, []string{srcName}, []string{ChannelConsole})
	mustCreate(t, e.K, p)
	if err := waitPipelineReady(ctx, e.K, p.Name, 2*time.Minute); err != nil {
		t.Fatal(err)
	}

	fp := "e2e-trace-run-" + stamp
	e.PostTask(t, srcName, fp, "trace "+marker)
	conv := e.ConversationFor(t, fp, time.Minute)
	t.Cleanup(func() {
		_ = e.K.Delete(context.Background(), &agentopsv1alpha1.Conversation{ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: conv.Name}})
	})

	// Subscribed via the forced-non-leader replica BEFORE the run's own
	// fixed head-start delay (test/stubruntime's traceDelay) elapses — the
	// hub replays nothing, so connecting late is itself a gap (design D4).
	sctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	resp := openTraceStream(sctx, t, sub.URL(), bearerPrefix+e.Values.AdapterToken)
	defer resp.Body.Close()
	frames := streamFrames(resp)

	conv = e.WaitRun(t, conv.Name, 1, 4*time.Minute)
	run := conv.Status.Runs[0]
	if run.Status != "succeeded" || !strings.Contains(run.Result, marker) {
		t.Fatalf("the stub's own trace directive must still succeed and echo the marker: %+v", run)
	}

	assertTraceKindsArrived(t, frames, marker, []string{"text", "tool.start", "tool.end"})
}

// nonLeaderReadyManagerPod names a READY manager pod that does not hold the
// leader-election Lease, so a connection forced onto it must cross the
// leader-proxy to reach anything the hub (leader-only, in-process) holds.
func nonLeaderReadyManagerPod(ctx context.Context, t *testing.T, e *Env) string {
	t.Helper()
	var found string
	waitFor(t, "a ready manager pod that is not the leader", 2*time.Minute, func() (bool, error) {
		leader := currentLeaderPod(t, ctx, e)
		pods, err := e.K.Pods(ctx, "app.kubernetes.io/name=agentops-manager")
		if err != nil {
			return false, err
		}
		for i := range pods {
			if pods[i].Name == leader || !managerPodReady(&pods[i]) {
				continue
			}
			found = pods[i].Name
			return true, nil
		}
		return false, nil
	})
	return found
}

func managerPodReady(pod *corev1.Pod) bool {
	if pod.Status.Phase != corev1.PodRunning {
		return false
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}

// openTraceStream opens GET /channel/trace/stream?adapter=console (the
// console's own ChannelAdapter carries spec.stateAccess: true,
// chart/templates/console.yaml, so design D5's table grants it every
// conversation's trace), retrying until the manager accepts it — the same
// shape openStateStream (state_stream_restart_test.go) already uses for a
// different stream.
func openTraceStream(ctx context.Context, t *testing.T, base, auth string) *http.Response {
	t.Helper()
	var resp *http.Response
	waitFor(t, "the trace stream to open", time.Minute, func() (bool, error) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/channel/trace/stream?adapter=console", http.NoBody)
		req.Header.Set("Authorization", auth)
		r, err := http.DefaultClient.Do(req)
		if err != nil || r.StatusCode != http.StatusOK {
			if r != nil {
				r.Body.Close()
			}
			return false, nil
		}
		resp = r
		return true, nil
	})
	return resp
}

// assertTraceKindsArrived waits until every kind in want has arrived on a
// frame naming marker, failing with whichever never did.
func assertTraceKindsArrived(t *testing.T, frames <-chan string, marker string, want []string) {
	t.Helper()
	seen := make(map[string]bool, len(want))
	deadline := time.After(90 * time.Second)
	for {
		if allTrue(seen, want) {
			return
		}
		select {
		case f, ok := <-frames:
			if !ok {
				t.Fatalf("the trace stream ended before every kind arrived through the non-leader replica: want %v, seen %v", want, seen)
			}
			if !strings.HasPrefix(f, "trace ") || !strings.Contains(f, marker) {
				continue
			}
			for _, kind := range want {
				if strings.Contains(f, `"kind":"`+kind+`"`) {
					seen[kind] = true
				}
			}
		case <-deadline:
			t.Fatalf("not every trace kind arrived through the non-leader replica within the deadline: want %v, seen %v", want, seen)
		}
	}
}

func allTrue(seen map[string]bool, want []string) bool {
	for _, kind := range want {
		if !seen[kind] {
			return false
		}
	}
	return true
}
