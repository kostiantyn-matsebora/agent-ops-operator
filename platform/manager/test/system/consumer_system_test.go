//go:build system

package system

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
)

// conversation-inputs-on-convoy-queues, task 10.6: what only a real kubelet
// and a real network can decide about the per-pod input-consumer — a killed
// container and a dropped manager connection, each mid-run.
//
// Both act on the node through the container runtime and the pod's own
// network namespace (`docker exec <node> crictl|nsenter`), never through the
// Kubernetes API, because the API can only DELETE a pod: neither fault is one.

// nodeExec runs a shell line on the k3d node and returns its stdout+stderr.
func nodeExec(ctx context.Context, e *Env, script string) (string, error) {
	out, err := exec.CommandContext(ctx, lookPath("docker"), "exec", coverNode(e.Cluster), "sh", "-c", script).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// containerRestarts is the kubelet's own restart count for one container of a
// runtime pod.
func containerRestarts(ctx context.Context, t *testing.T, e *Env, pod, container string) int32 {
	t.Helper()
	var p corev1.Pod
	if err := e.K.Get(ctx, types.NamespacedName{Namespace: ConversationsNamespace, Name: pod}, &p); err != nil {
		t.Fatalf("reading pod %s: %v", pod, err)
	}
	for _, cs := range p.Status.ContainerStatuses {
		if cs.Name == container {
			return cs.RestartCount
		}
	}
	t.Fatalf("pod %s has no container status for %s: %+v", pod, container, p.Status.ContainerStatuses)
	return 0
}

// logPodContainers writes the pod's phase and every container's state and
// restart count into the test log, when the test failed.
func logPodContainers(ctx context.Context, t *testing.T, e *Env, name string) {
	t.Helper()
	if !t.Failed() {
		return
	}
	var p corev1.Pod
	if err := e.K.Get(ctx, types.NamespacedName{Namespace: ConversationsNamespace, Name: name}, &p); err != nil {
		t.Logf("pod %s: %v", name, err)
		return
	}
	t.Logf("pod %s phase=%s restartPolicy=%s", name, p.Status.Phase, p.Spec.RestartPolicy)
	for _, cs := range p.Status.ContainerStatuses {
		t.Logf("  container %s restarts=%d state=%+v", cs.Name, cs.RestartCount, cs.State)
	}
}

// runningContainerID is the container runtime's id of one running container
// of a pod, "" when none is running.
func runningContainerID(ctx context.Context, e *Env, pod, container string) (string, error) {
	return nodeExec(ctx, e, fmt.Sprintf(
		"crictl ps --state running -q --label io.kubernetes.pod.name=%s --label io.kubernetes.container.name=%s --label io.kubernetes.pod.namespace=%s",
		pod, container, ConversationsNamespace))
}

// inflightRun waits for the conversation to carry an inflight run and returns it
// with the pod it runs on.
func inflightRun(ctx context.Context, t *testing.T, e *Env, name string) (*agentopsv1alpha1.Conversation, *agentopsv1alpha1.InflightRun) {
	t.Helper()
	var conv *agentopsv1alpha1.Conversation
	waitFor(t, "an inflight run on "+name, 3*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, name)
		if err != nil {
			return false, err
		}
		conv = c
		return c.Status.Inflight != nil && c.Status.RuntimePod != "", nil
	})
	return conv, conv.Status.Inflight
}

// startHeldConversation posts one `hold` task and returns its conversation
// once the run is inflight.
func startHeldConversation(ctx context.Context, t *testing.T, e *Env, tag string, hold time.Duration) (*agentopsv1alpha1.Conversation, *agentopsv1alpha1.InflightRun) {
	t.Helper()
	fp := fmt.Sprintf("e2e-%s-%d", tag, time.Now().UnixNano())
	e.PostTask(t, SourceTasks, fp, fmt.Sprintf("hold %d", int(hold.Seconds())))
	conv := e.ConversationFor(t, fp, 2*time.Minute)
	t.Cleanup(func() { _ = e.K.Delete(context.Background(), conv) })
	return inflightRun(ctx, t, e, conv.Name)
}

// TestKilledInputConsumerReattachesAndTheRunFinishesOnce is the first half of
// task 10.6: SIGKILL the input-consumer container while the harness is
// mid-run. The consumer is a separate container precisely so a restart of it
// does not kill the run (design, rejected alternative "one container"): the
// restarted consumer asks `GET /work` with its own identity, is handed the
// unit it already holds, reattaches to the same run on the harness and
// reports it — one run, never two.
func TestKilledInputConsumerReattachesAndTheRunFinishesOnce(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()

	conv, inflight := startHeldConversation(ctx, t, e, "consumer-kill", 90*time.Second)
	pod, runID := conv.Status.RuntimePod, inflight.RunID
	t.Cleanup(func() { logPodContainers(ctx, t, e, pod) })

	var id string
	waitFor(t, "the input-consumer container to be running", time.Minute, func() (bool, error) {
		var err error
		id, err = runningContainerID(ctx, e, pod, "input-consumer")
		return id != "", err
	})
	// Let the run settle under the consumer's supervision before the fault.
	time.Sleep(10 * time.Second)
	if out, err := nodeExec(ctx, e, "crictl stop -t 0 "+id); err != nil {
		t.Fatalf("killing the input-consumer container %s: %v\n%s", id, err, out)
	}

	waitFor(t, "the kubelet to restart the killed input-consumer", 2*time.Minute, func() (bool, error) {
		return containerRestarts(ctx, t, e, pod, "input-consumer") >= 1, nil
	})

	conv = e.WaitRun(t, conv.Name, 1, 4*time.Minute)
	run := conv.Status.Runs[0]
	if run.Status != "succeeded" || !strings.Contains(run.Result, "held for") {
		t.Fatalf("the run must finish successfully across the consumer's restart: %+v", run)
	}
	if conv.Status.RuntimePod != pod {
		t.Fatalf("the run must finish on the SAME pod (the harness kept running): pod %q -> %q", pod, conv.Status.RuntimePod)
	}
	if run.RunID != "" && run.RunID != runID {
		t.Fatalf("the reattached run must keep its run id: %q -> %q", runID, run.RunID)
	}
	assertExactlyNFinishedRuns(ctx, t, e, conv.Name, runCountAssertion{n: 1, buffer: 30 * time.Second,
		what: "a run whose input-consumer was killed mid-run"})
}

// podNetnsPID is the pid whose network namespace is the pod's own.
func podNetnsPID(ctx context.Context, e *Env, pod string) (string, error) {
	sandbox, err := nodeExec(ctx, e, fmt.Sprintf(
		"crictl pods --state ready -q --name '^%s$' --namespace %s", pod, ConversationsNamespace))
	if err != nil || sandbox == "" {
		return "", fmt.Errorf("no ready sandbox for pod %s: %v %q", pod, err, sandbox)
	}
	raw, err := nodeExec(ctx, e, "crictl inspectp "+strings.Fields(sandbox)[0])
	if err != nil {
		return "", fmt.Errorf("inspecting the sandbox: %v\n%s", err, raw)
	}
	var doc struct {
		Info struct {
			PID int `json:"pid"`
		} `json:"info"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil || doc.Info.PID == 0 {
		return "", fmt.Errorf("no sandbox pid in the inspect output: %v", err)
	}
	return strconv.Itoa(doc.Info.PID), nil
}

// managerPort is the one port the runtime pod's work traffic leaves for.
const managerPort = "8080"

// dropManagerTraffic makes every non-loopback connection of the pod to the
// manager's port vanish (packets dropped, established connections included),
// and returns the function that restores it. Loopback stays: the harness and
// the input-consumer still talk to each other.
func dropManagerTraffic(ctx context.Context, t *testing.T, e *Env, pod string) (restore func()) {
	t.Helper()
	pid, err := podNetnsPID(ctx, e, pod)
	if err != nil {
		t.Fatal(err)
	}
	rule := "OUTPUT -p tcp --dport " + managerPort + " ! -d 127.0.0.1 -j DROP"
	if out, err := nodeExec(ctx, e, fmt.Sprintf("nsenter -t %s -n iptables -I %s", pid, rule)); err != nil {
		t.Fatalf("dropping the pod's manager traffic: %v\n%s", err, out)
	}
	restored := false
	restore = func() {
		if restored {
			return
		}
		restored = true
		if out, err := nodeExec(context.Background(), e, fmt.Sprintf("nsenter -t %s -n iptables -D %s", pid, rule)); err != nil {
			t.Errorf("restoring the pod's manager traffic: %v\n%s", err, out)
		}
	}
	t.Cleanup(restore)
	return restore
}

// TestDroppedManagerConnectionReturnsTheInputWithinALeaseAndItRunsOnce is the
// second half of task 10.6: the pod loses its connection to the manager mid-run
// and keeps it lost for longer than one bus-wide lease. Nobody renews, so the
// lease lapses and the bus makes the input Ready again; when the link comes
// back the consumer carries on and the conversation records exactly ONE
// finished run, with its claim settled and nothing left waiting.
//
// What this lane can observe is the outcome, not the lapse itself: with a
// single consumer and nobody else claiming, a lapsed claim is not visibly taken
// by anyone, and the consumer's own report after the link returns settles it
// (the lane's "ran once" is what a redelivery to a second runner would break).
// That the lapsed input is Ready for another claimant within one lease is
// pinned on the real NATS bus by TestAVanishedHolderReturnsTheInputWithinOneLease.
func TestDroppedManagerConnectionReturnsTheInputWithinALeaseAndItRunsOnce(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	lease := busLease(t)

	conv, _ := startHeldConversation(ctx, t, e, "consumer-drop", 45*time.Second)
	pod := conv.Status.RuntimePod
	time.Sleep(10 * time.Second) // mid-run, under the consumer's supervision
	restore := dropManagerTraffic(ctx, t, e, pod)

	// Longer than one lease, plus the margin the broker's own redelivery tick needs.
	time.Sleep(lease + 45*time.Second)
	restore()

	conv = e.WaitRun(t, conv.Name, 1, 4*time.Minute)
	if len(conv.Status.Runs) != 1 || conv.Status.Runs[0].Status != "succeeded" {
		t.Fatalf("the input must run exactly once and succeed after the drop: %+v", conv.Status.Runs)
	}
	waitFor(t, "the claim to be settled after the link returned", 2*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, conv.Name)
		return err == nil && c.Status.Inflight == nil, err
	})
	assertExactlyNFinishedRuns(ctx, t, e, conv.Name, runCountAssertion{n: 1, buffer: 30 * time.Second,
		what: "an input whose holder lost the manager connection for longer than a lease"})
}

// podUIDOf is the UID of the runtime pod currently named for the conversation
// ("" when there is none): a replacement pod keeps the NAME and has a new UID,
// which is the only thing that tells a woken parent from a surviving one.
func podUIDOf(ctx context.Context, e *Env, conv string) (types.UID, corev1.PodPhase) {
	var p corev1.Pod
	if err := e.K.Get(ctx, types.NamespacedName{Namespace: ConversationsNamespace, Name: runtimepod.PodName(conv)}, &p); err != nil {
		return "", ""
	}
	return p.UID, p.Status.Phase
}

// TestNestedCoordinatorChainWakesEveryParentWithANewPodOnARealKubelet is task
// 10.5 (task 5.3's chain on a real kubelet): a root Coordinator invokes a
// nested Coordinator member, which invokes a plain member. Each parent makes
// its move inside its own run's window and then goes idle, so its pod exits
// after its run (the pack's idle window is one minute); the leaf runs LONGER
// than that window, so by the time its result comes back both parents have no
// pod. Each result must wake its parent with a NEW pod, and the chain must end
// with the result at the root.
func TestNestedCoordinatorChainWakesEveryParentWithANewPodOnARealKubelet(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := strconv.FormatInt(time.Now().UnixNano(), 10)

	// Seconds the leaf runs. A parent's pod exits one idle minute after its LAST
	// run, and the nested member's first run answers the root early (every
	// member run's result is an input to its parent), so the root idles from
	// about parentHold+10s: the leaf must outlast two idle windows.
	const leafHold = 170
	const parentHold = 30
	coordName := func(i int) string { return fmt.Sprintf("e2e-wake-co-%s-%d", stamp, i) }
	leafCapName := "e2e-wake-leaf-" + stamp
	mustCreate(t, e.K, agentCapability(leafCapName, ProfileStub))
	mkChainCoordinators(t, ctx, e, stamp, 2, coordName, leafCapName)

	fp := "e2e-wake-root-" + stamp
	e.PostTask(t, "e2e-chain-src-"+stamp, fp, fmt.Sprintf("hold %d level-1-%s", parentHold, stamp))
	root := e.ConversationFor(t, fp, 2*time.Minute)
	t.Cleanup(func() { _ = e.K.Delete(context.Background(), root) })
	t.Cleanup(func() { logConversationStates(t, ctx, e) })

	// Level 2, a Coordinator member, invoked while the root's run is inflight;
	// level 3, a plain member, invoked while level 2's run is inflight.
	waitFor(t, "the root inflight", 2*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, root.Name)
		return err == nil && c.Status.Inflight != nil, err
	})
	rootPod1, _ := podUIDOf(ctx, e, root.Name)
	nested := e.invokeMember(t, coordName(1), root.Name, "child", fmt.Sprintf("hold %d level-2-%s", parentHold, stamp))
	waitFor(t, "the nested member inflight", 2*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, nested)
		return err == nil && c.Status.Inflight != nil, err
	})
	nestedPod1, _ := podUIDOf(ctx, e, nested)
	leaf := e.invokeMember(t, coordName(2), nested, "child", fmt.Sprintf("hold %d leaf-%s", leafHold, stamp))
	t.Cleanup(func() {
		for _, n := range []string{nested, leaf} {
			_ = e.K.Delete(context.Background(), &agentopsv1alpha1.Conversation{ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: n}})
		}
	})
	if rootPod1 == "" || nestedPod1 == "" {
		t.Fatalf("both parents must have had a pod while their run was inflight: root %q nested %q", rootPod1, nestedPod1)
	}

	// Precondition of the lane: both parents' pods exit after their run, while
	// the leaf is still running.
	for _, p := range []struct {
		conv string
		uid  types.UID
	}{{root.Name, rootPod1}, {nested, nestedPod1}} {
		waitFor(t, "the pod of "+p.conv+" to exit after its run", 3*time.Minute, func() (bool, error) {
			uid, phase := podUIDOf(ctx, e, p.conv)
			return uid != p.uid || phase == corev1.PodSucceeded || phase == corev1.PodFailed, nil
		})
	}
	if c, err := e.K.Conversation(ctx, leaf); err != nil || len(c.Status.Runs) != 0 {
		t.Fatalf("the leaf must still be running when its parents' pods have gone (err %v): %+v", err, c)
	}

	// The leaf's result wakes the nested member, whose own close bubbles to the
	// root: each parent runs again, on a NEW pod.
	e.WaitRun(t, leaf, 1, 6*time.Minute)
	rootBefore, err := e.K.Conversation(ctx, root.Name)
	if err != nil {
		t.Fatal(err)
	}
	rootRuns := finishedRuns(rootBefore)
	waitFor(t, "the root to run a result that arrived after its pod exited", 4*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, root.Name)
		if err != nil {
			return false, err
		}
		return finishedRuns(c) > rootRuns && memberInput(c, ""), nil
	})
	for _, p := range []struct {
		conv string
		uid  types.UID
	}{{root.Name, rootPod1}, {nested, nestedPod1}} {
		if uid, _ := podUIDOf(ctx, e, p.conv); uid == p.uid {
			t.Fatalf("%s ran its child's result on the pod it had before, instead of a NEW pod (uid %s)", p.conv, uid)
		}
	}
	nestedConv, err := e.K.Conversation(ctx, nested)
	if err != nil {
		t.Fatal(err)
	}
	if !memberInput(nestedConv, "held for") || finishedRuns(nestedConv) < 2 {
		t.Fatalf("the nested member must run the leaf's own result (a member-origin input) after its first run: %+v", nestedConv.Status.Runs)
	}
}

// finishedRuns counts a conversation's finished runs.
func finishedRuns(c *agentopsv1alpha1.Conversation) int {
	n := 0
	for i := range c.Status.Runs {
		if c.Status.Runs[i].FinishedAt != nil {
			n++
		}
	}
	return n
}

// memberInput reports whether any run of c consumed a member-origin input
// containing text (any text when empty).
func memberInput(c *agentopsv1alpha1.Conversation, text string) bool {
	for _, r := range c.Status.Runs {
		for _, in := range r.Inputs {
			if in.Origin == agentopsv1alpha1.OriginMember && strings.Contains(in.Text, text) {
				return true
			}
		}
	}
	return false
}
