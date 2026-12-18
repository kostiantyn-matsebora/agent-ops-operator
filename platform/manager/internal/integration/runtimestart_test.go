// A runtime pod that never STARTS used to hold its capacity slot forever.
//
// On 2026-08-20 a corrupt filesystem on the shared context volume left five pods
// in ContainerCreating for fifteen hours. They held every slot, six more
// conversations starved behind them, and nothing anywhere said why: the only
// condition on the stuck conversations read DeliveryPending=False /
// AllDelivered, which looks like health.
//
// envtest runs no kubelet, so a created runtime pod stays Pending forever —
// which is precisely the stuck pod these tests need, with no fault injection
// at all. A tiny start deadline is the only thing test-specific here.
package integration

import (
	"context"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/controller"
)

// markPodUnschedulableOnVolume gives a pod the status a kubelet writes when a
// volume will not attach: scheduled, but never ready to start containers.
func markPodUnschedulableOnVolume(t *testing.T, conv string) {
	t.Helper()
	var pod corev1.Pod
	key := types.NamespacedName{Namespace: ns, Name: "agentops-conv-" + conv}
	if err := k8sClient.Get(context.Background(), key, &pod); err != nil {
		t.Fatalf("get pod for %s: %v", conv, err)
	}
	patch := client.MergeFrom(pod.DeepCopy())
	pod.Status.Phase = corev1.PodPending
	pod.Status.Conditions = []corev1.PodCondition{
		{Type: corev1.PodScheduled, Status: corev1.ConditionTrue, LastTransitionTime: metav1.Now()},
		{
			Type: corev1.PodReadyToStartContainers, Status: corev1.ConditionFalse,
			Reason:             "ContainersNotReady",
			Message:            "Waiting for volume share to be available",
			LastTransitionTime: metav1.Now(),
		},
	}
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name:  "runtime",
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}},
	}}
	if err := k8sClient.Status().Patch(context.Background(), &pod, patch); err != nil {
		t.Fatalf("patch pod status for %s: %v", conv, err)
	}
}

func conditionOf(t *testing.T, name, condType string) *metav1.Condition {
	t.Helper()
	var conv agentopsv1alpha1.Conversation
	if err := k8sClient.Get(context.Background(),
		types.NamespacedName{Namespace: ns, Name: name}, &conv); err != nil {
		t.Fatalf("get %s: %v", name, err)
	}
	return apimeta.FindStatusCondition(conv.Status.Conditions, condType)
}

// TestUnstartedPodIsReapedAndSaysWhy is the whole outage in one test: a pod
// that cannot start is removed, and the conversation carries the kubelet's own
// explanation rather than a bare timeout.
func TestUnstartedPodIsReapedAndSaysWhy(t *testing.T) {
	r := reconcilerWithCap(nil, 100)
	r.RuntimeStartDeadline = time.Nanosecond // every pod is instantly overdue

	mkProfile(t, "p-stuck")
	mkChanConv(t, "stuck-1", "p-stuck")
	reconcileWith(t, r, "stuck-1")
	if !podExists(t, "stuck-1") {
		t.Fatal("expected a runtime pod on first reconcile")
	}
	markPodUnschedulableOnVolume(t, "stuck-1")

	reconcileWith(t, r, "stuck-1")
	if podExists(t, "stuck-1") {
		t.Fatal("a pod past its start deadline must be reaped, not left holding a slot")
	}

	cond := conditionOf(t, "stuck-1", controller.ConditionRuntimeStarted)
	if cond == nil {
		t.Fatal("no RuntimeStarted condition: the outage's real failure was silence")
	}
	if cond.Status != metav1.ConditionFalse {
		t.Fatalf("RuntimeStarted = %v, want False", cond.Status)
	}
	if cond.Reason != controller.ReasonVolumeUnavailable {
		t.Fatalf("reason = %q, want %q", cond.Reason, controller.ReasonVolumeUnavailable)
	}
	// The point of the whole mechanism: an operator reading this learns what
	// is wrong, not merely that a timer expired.
	if want := "Waiting for volume share to be available"; !strings.Contains(cond.Message, want) {
		t.Fatalf("condition message must quote the kubelet: got %q, want it to contain %q",
			cond.Message, want)
	}
}

// TestStuckPodHoldsItsSlotUntilReaped pins the half that must NOT change. A
// stuck pod still counts against the cap while it exists — un-counting it would
// provision past the cap against resources the cluster has not released.
func TestStuckPodHoldsItsSlotUntilReaped(t *testing.T) {
	r := reconcilerWithCap(nil, 1) // one slot, so the second must wait
	r.RuntimeStartDeadline = time.Hour

	mkProfile(t, "p-hold")
	mkChanConv(t, "holder-1", "p-hold")
	reconcileWith(t, r, "holder-1")
	if !podExists(t, "holder-1") {
		t.Fatal("expected a runtime pod for the first conversation")
	}
	markPodUnschedulableOnVolume(t, "holder-1")

	mkChanConv(t, "waiter-1", "p-hold")
	reconcileWith(t, r, "waiter-1")

	if podExists(t, "waiter-1") {
		t.Fatal("the cap was exceeded: a stuck pod must still count as active")
	}
	if got := phaseOf(t, "waiter-1"); got != agentopsv1alpha1.ConversationPending {
		t.Fatalf("waiter phase = %q, want Pending", got)
	}
}

// TestReapingAStuckPodFreesTheSlot: deletion is what frees capacity, through
// the promotion path that already exists. This is the difference between the
// fix and the mistake it avoids — the slot comes back because the pod is gone,
// not because it stopped being counted.
func TestReapingAStuckPodFreesTheSlot(t *testing.T) {
	r := reconcilerWithCap(nil, 1)
	r.RuntimeStartDeadline = time.Hour

	mkProfile(t, "p-free")
	mkChanConv(t, "holder-2", "p-free")
	reconcileWith(t, r, "holder-2")
	markPodUnschedulableOnVolume(t, "holder-2")

	mkChanConv(t, "waiter-2", "p-free")
	reconcileWith(t, r, "waiter-2")
	if podExists(t, "waiter-2") {
		t.Fatal("waiter should be blocked while the stuck pod holds the only slot")
	}

	// The deadline passes for the holder.
	r.RuntimeStartDeadline = time.Nanosecond
	reconcileWith(t, r, "holder-2")
	if podExists(t, "holder-2") {
		t.Fatal("holder's pod should have been reaped")
	}

	// A fresh reconciler with no backoff stands in for the requeue that would
	// follow the cooldown; the point under test is that the slot is free.
	r2 := reconcilerWithCap(nil, 1)
	r2.RuntimeStartDeadline = time.Hour
	reconcileWith(t, r2, "waiter-2")
	if !podExists(t, "waiter-2") {
		t.Fatal("the freed slot must be usable by the waiting conversation")
	}
}

// TestRepeatedStartFailuresBackOff: a permanently broken volume must not be
// retried at reconcile speed. The count is on status so it survives a restart.
func TestRepeatedStartFailuresBackOff(t *testing.T) {
	r := reconcilerWithCap(nil, 100)
	r.RuntimeStartDeadline = time.Nanosecond

	mkProfile(t, "p-backoff")
	mkChanConv(t, "backoff-1", "p-backoff")
	reconcileWith(t, r, "backoff-1")
	markPodUnschedulableOnVolume(t, "backoff-1")
	reconcileWith(t, r, "backoff-1") // reap #1

	var conv agentopsv1alpha1.Conversation
	if err := k8sClient.Get(context.Background(),
		types.NamespacedName{Namespace: ns, Name: "backoff-1"}, &conv); err != nil {
		t.Fatal(err)
	}
	if conv.Status.RuntimeStartFailures != 1 {
		t.Fatalf("failures = %d, want 1", conv.Status.RuntimeStartFailures)
	}
	if conv.Status.LastRuntimeStartFailure == nil {
		t.Fatal("the failure must be stamped, or the backoff has no origin")
	}

	// Immediately after a failure the conversation is inside its cooldown, so
	// no replacement pod is created and the reconcile asks to be requeued.
	res := reconcileWith(t, r, "backoff-1")
	if podExists(t, "backoff-1") {
		t.Fatal("a replacement pod must not be created inside the backoff window")
	}
	if res.RequeueAfter <= 0 {
		t.Fatal("expected a requeue for the remaining backoff, so recovery is prompt")
	}
}

// failInitContainer gives a pod the status a kubelet writes when an
// ordinary init container exits non-zero under a pod that is NOT restarted
// (phase Failed, in seconds, long before any start deadline — an unreachable
// repository is exactly this shape, multi-repo-workspace design D9). Every
// runtime pod is now restartPolicy OnFailure, where the same failure shows as
// restartInitContainerInBackoff below; a pod that still reaches Failed (an
// eviction, a deadline) is reaped the same way.
func failInitContainer(t *testing.T, conv, container, message string) {
	t.Helper()
	var pod corev1.Pod
	key := types.NamespacedName{Namespace: ns, Name: "agentops-conv-" + conv}
	if err := k8sClient.Get(context.Background(), key, &pod); err != nil {
		t.Fatalf("get pod for %s: %v", conv, err)
	}
	patch := client.MergeFrom(pod.DeepCopy())
	pod.Status.Phase = corev1.PodFailed
	pod.Status.Conditions = []corev1.PodCondition{
		{Type: corev1.PodScheduled, Status: corev1.ConditionTrue, LastTransitionTime: metav1.Now()},
	}
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{
		Name: container,
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			ExitCode: 1, Message: message,
		}},
	}}
	// The agent container never ran — this IS the gap task 4.4 closes: no
	// entry at all, exactly as the kubelet never having created it reads.
	pod.Status.ContainerStatuses = nil
	if err := k8sClient.Status().Patch(context.Background(), &pod, patch); err != nil {
		t.Fatalf("patch pod status for %s: %v", conv, err)
	}
}

// TestUnreachableRepositoryFailsThePodAndSaysWhy is multi-repo-workspace
// task 4.4's own test: an init container clone failure reaps the pod WITHOUT
// waiting for any start deadline (phase Failed arrives in seconds), and the condition carries the kubelet's own
// termination message verbatim — never swallowed by the ordinary "worker
// exited" deletion a ran-then-crashed agent takes instead.
func TestUnreachableRepositoryFailsThePodAndSaysWhy(t *testing.T) {
	r := reconcilerWithCap(nil, 100)
	r.RuntimeStartDeadline = time.Hour // irrelevant here: Failed is reaped on sight

	mkProfile(t, "p-clone-fail")
	mkChanConv(t, "clone-fail-1", "p-clone-fail")
	reconcileWith(t, r, "clone-fail-1")
	if !podExists(t, "clone-fail-1") {
		t.Fatal("expected a runtime pod on first reconcile")
	}
	failInitContainer(t, "clone-fail-1", "workspace-sync",
		`repository "infra": clone failed: authentication required`)

	reconcileWith(t, r, "clone-fail-1")
	if podExists(t, "clone-fail-1") {
		t.Fatal("a pod whose clone failed must be reaped, not left around")
	}

	cond := conditionOf(t, "clone-fail-1", controller.ConditionRuntimeStarted)
	if cond == nil {
		t.Fatal("no RuntimeStarted condition: an unmet clone must not fail silently")
	}
	if cond.Status != metav1.ConditionFalse {
		t.Fatalf("RuntimeStarted = %v, want False", cond.Status)
	}
	if cond.Reason != controller.ReasonInitContainerFailed {
		t.Fatalf("reason = %q, want %q", cond.Reason, controller.ReasonInitContainerFailed)
	}
	if want := `repository "infra": clone failed: authentication required`; !strings.Contains(cond.Message, want) {
		t.Fatalf("condition message must quote the kubelet verbatim: got %q, want it to contain %q",
			cond.Message, want)
	}
	if !strings.Contains(cond.Message, "workspace-sync") {
		t.Fatalf("condition message must name the failing container, got %q", cond.Message)
	}
}

// TestAWorkerThatRanAndExitedIsNotMisreportedAsAnInitFailure pins the half
// that must NOT change: an agent that actually ran and then exited non-zero
// is the ordinary "worker exited" case, not a start failure — no
// RuntimeStarted condition, and the SAME cleanup as before (the failed pod
// is deleted and, since this conversation still has pending work, a fresh
// one takes its place in the same pass — "inflight re-dispatches").
func TestAWorkerThatRanAndExitedIsNotMisreportedAsAnInitFailure(t *testing.T) {
	r := reconcilerWithCap(nil, 100)
	r.RuntimeStartDeadline = time.Hour

	mkProfile(t, "p-worker-crash")
	mkChanConv(t, "worker-crash-1", "p-worker-crash")
	reconcileWith(t, r, "worker-crash-1")
	if !podExists(t, "worker-crash-1") {
		t.Fatal("expected a runtime pod on first reconcile")
	}

	var pod corev1.Pod
	key := types.NamespacedName{Namespace: ns, Name: "agentops-conv-worker-crash-1"}
	if err := k8sClient.Get(context.Background(), key, &pod); err != nil {
		t.Fatal(err)
	}
	firstPodUID := pod.UID
	patch := client.MergeFrom(pod.DeepCopy())
	pod.Status.Phase = corev1.PodFailed
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name:  "harness",
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1}},
	}}
	if err := k8sClient.Status().Patch(context.Background(), &pod, patch); err != nil {
		t.Fatal(err)
	}

	reconcileWith(t, r, "worker-crash-1")

	// The ORIGINAL failed pod is gone — replaced, not left around — and
	// nothing claims a start failure for it.
	var after corev1.Pod
	if err := k8sClient.Get(context.Background(), key, &after); err == nil && after.UID == firstPodUID {
		t.Fatal("the exited pod must have been deleted, not left in place")
	}
	if cond := conditionOf(t, "worker-crash-1", controller.ConditionRuntimeStarted); cond != nil {
		t.Fatalf("an agent that ran and crashed must not be reported as a start failure: %+v", cond)
	}
}

// markPodImagePullFailure gives a pod the status a kubelet writes when the
// image cannot be pulled: scheduled, volumes fine, container stuck on the
// registry. Deliberately distinct from the volume case, because the whole
// point of the classification is that these two must not be confused.
func markPodImagePullFailure(t *testing.T, conv string) {
	t.Helper()
	var pod corev1.Pod
	key := types.NamespacedName{Namespace: ns, Name: "agentops-conv-" + conv}
	if err := k8sClient.Get(context.Background(), key, &pod); err != nil {
		t.Fatalf("get pod for %s: %v", conv, err)
	}
	patch := client.MergeFrom(pod.DeepCopy())
	pod.Status.Phase = corev1.PodPending
	pod.Status.Conditions = []corev1.PodCondition{
		{Type: corev1.PodScheduled, Status: corev1.ConditionTrue, LastTransitionTime: metav1.Now()},
		{Type: corev1.PodReadyToStartContainers, Status: corev1.ConditionFalse, LastTransitionTime: metav1.Now()},
	}
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name: "runtime",
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
			Reason: "ImagePullBackOff", Message: "back-off pulling image",
		}},
	}}
	if err := k8sClient.Status().Patch(context.Background(), &pod, patch); err != nil {
		t.Fatalf("patch pod status for %s: %v", conv, err)
	}
}

// restartInitContainerInBackoff is the status a kubelet writes for an init
// container it restarts in place (restartPolicy OnFailure): the pod stays
// Pending, the container waits in CrashLoopBackOff, and the failed attempt is
// only in its last termination state.
func restartInitContainerInBackoff(t *testing.T, conv, container, message string) {
	t.Helper()
	pod := getRuntimePod(t, conv)
	patch := client.MergeFrom(pod.DeepCopy())
	pod.Status.Phase = corev1.PodPending
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{
		Name: container, RestartCount: 1,
		State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
		LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Message: message}},
	}}
	pod.Status.ContainerStatuses = nil
	if err := k8sClient.Status().Patch(context.Background(), &pod, patch); err != nil {
		t.Fatalf("patch pod status for %s: %v", conv, err)
	}
}

func getRuntimePod(t *testing.T, conv string) corev1.Pod {
	t.Helper()
	var pod corev1.Pod
	key := types.NamespacedName{Namespace: ns, Name: "agentops-conv-" + conv}
	if err := k8sClient.Get(context.Background(), key, &pod); err != nil {
		t.Fatalf("get pod for %s: %v", conv, err)
	}
	return pod
}

// With restartPolicy OnFailure a failing clone no longer fails the pod: the
// kubelet restarts the init container and the pod waits Pending. It is still a
// start failure, reaped at once with the kubelet's own message, not after the
// start deadline.
func TestAnInitContainerRestartedInPlaceIsStillAStartFailure(t *testing.T) {
	r := reconcilerWithCap(nil, 100)
	r.RuntimeStartDeadline = time.Hour

	mkProfile(t, "p-init-backoff")
	mkChanConv(t, "init-backoff-1", "p-init-backoff")
	reconcileWith(t, r, "init-backoff-1")
	firstUID := getRuntimePod(t, "init-backoff-1").UID
	restartInitContainerInBackoff(t, "init-backoff-1", "workspace-sync", `repository "infra": clone failed`)

	reconcileWith(t, r, "init-backoff-1")
	if pod, err := tryRuntimePod("init-backoff-1"); err == nil && pod.UID == firstUID {
		t.Fatal("a pod whose init container is in back-off must be reaped without waiting for the deadline")
	}
	cond := conditionOf(t, "init-backoff-1", controller.ConditionRuntimeStarted)
	if cond == nil || cond.Reason != controller.ReasonInitContainerFailed ||
		!strings.Contains(cond.Message, `repository "infra": clone failed`) {
		t.Fatalf("condition = %+v, want InitContainerFailed quoting the kubelet", cond)
	}
}

func tryRuntimePod(conv string) (corev1.Pod, error) {
	var pod corev1.Pod
	err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: "agentops-conv-" + conv}, &pod)
	return pod, err
}

// A harness that keeps crashing leaves the pod in phase Running under
// restartPolicy OnFailure. It is reaped as an exited pod (not a start failure:
// the harness ran), so it cannot hold its slot for good.
func TestAPodWhoseHarnessCrashLoopsInPhaseRunningIsReaped(t *testing.T) {
	r := reconcilerWithCap(nil, 100)
	r.RuntimeStartDeadline = time.Hour

	mkProfile(t, "p-crashloop")
	mkChanConv(t, "crashloop-1", "p-crashloop")
	reconcileWith(t, r, "crashloop-1")
	pod := getRuntimePod(t, "crashloop-1")
	firstUID := pod.UID
	patch := client.MergeFrom(pod.DeepCopy())
	pod.Status.Phase = corev1.PodRunning
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{
		{Name: "input-consumer", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
		{
			Name: "harness", RestartCount: 4,
			State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
			LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1}},
		},
	}
	if err := k8sClient.Status().Patch(context.Background(), &pod, patch); err != nil {
		t.Fatal(err)
	}

	reconcileWith(t, r, "crashloop-1")
	if after, err := tryRuntimePod("crashloop-1"); err == nil && after.UID == firstUID {
		t.Fatal("a crash-looping pod must be deleted, not left holding its slot")
	}
	if cond := conditionOf(t, "crashloop-1", controller.ConditionRuntimeStarted); cond != nil {
		t.Fatalf("a harness that ran and crashed is not a start failure: %+v", cond)
	}
}
