package controller

import (
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// podAt builds a pod created `age` ago with the given phase and conditions.
func podAt(age time.Duration, phase corev1.PodPhase, conds ...corev1.PodCondition) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "agentops-conv-x",
			CreationTimestamp: metav1.NewTime(time.Now().Add(-age)),
		},
		Status: corev1.PodStatus{Phase: phase, Conditions: conds},
	}
}

func cond(t corev1.PodConditionType, s corev1.ConditionStatus, reason, msg string) corev1.PodCondition {
	return corev1.PodCondition{Type: t, Status: s, Reason: reason, Message: msg}
}

func TestRuntimeStartOverdue(t *testing.T) {
	deadline := 10 * time.Minute
	now := time.Now()

	cases := []struct {
		name string
		pod  *corev1.Pod
		want bool
	}{
		{"fresh pending pod is not overdue", podAt(time.Minute, corev1.PodPending), false},
		{"stuck pending pod is overdue", podAt(30*time.Minute, corev1.PodPending), true},
		// The whole point of the cap invariant: a running pod is doing its job,
		// and an exited one is already handled by the exit reaping.
		{"running pod is never overdue", podAt(30*time.Minute, corev1.PodRunning), false},
		{"succeeded pod is never overdue", podAt(30*time.Minute, corev1.PodSucceeded), false},
		{"failed pod is never overdue", podAt(30*time.Minute, corev1.PodFailed), false},
		// Exactly at the deadline is not yet past it.
		{"at the deadline is not overdue", podAt(deadline, corev1.PodPending), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := runtimeStartOverdue(tc.pod, deadline, now); got != tc.want {
				t.Fatalf("runtimeStartOverdue = %v, want %v", got, tc.want)
			}
		})
	}
}

// The classification is what decides whether a failure may be offered to the
// storage breaker. Misfiling an image pull as a volume problem would hold every
// conversation in the install for a reason that has nothing to do with storage.
func TestClassifyStuckPod(t *testing.T) {
	t.Run("unattachable volume is storage-attributable", assertUnattachableVolumeIsStorageAttributable)
	t.Run("unschedulable is not storage", assertUnschedulableIsNotStorage)
	t.Run("image pull failure is not storage", assertImagePullFailureIsNotStorage)
	t.Run("a missing configmap is not filed as an image problem", assertMissingConfigMapNotFiledAsImageProblem)
	t.Run("an unclassifiable pod says so honestly", assertUnclassifiablePodSaysSoHonestly)
	t.Run("a failed init container names itself", assertAFailedInitContainerNamesItself)
	t.Run("a clean init container is not blamed", assertACleanInitContainerIsNotBlamed)
}

func assertUnattachableVolumeIsStorageAttributable(t *testing.T) {
	pod := podAt(30*time.Minute, corev1.PodPending,
		cond(corev1.PodScheduled, corev1.ConditionTrue, "", ""),
		cond(corev1.PodReadyToStartContainers, corev1.ConditionFalse, "", ""),
	)
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}},
	}}
	got := classifyStuckPod(pod)
	if got.Reason != ReasonVolumeUnavailable {
		t.Fatalf("reason = %q, want %q", got.Reason, ReasonVolumeUnavailable)
	}
	if !got.Storage {
		t.Fatal("an unattachable volume must be storage-attributable")
	}
	if !strings.Contains(got.Message, "ContainerCreating") {
		t.Fatalf("message should carry the kubelet's own waiting reason, got %q", got.Message)
	}
}

func assertUnschedulableIsNotStorage(t *testing.T) {
	got := classifyStuckPod(podAt(30*time.Minute, corev1.PodPending,
		cond(corev1.PodScheduled, corev1.ConditionFalse, "Unschedulable", "0/5 nodes are available"),
	))
	if got.Reason != ReasonUnschedulable {
		t.Fatalf("reason = %q, want %q", got.Reason, ReasonUnschedulable)
	}
	if got.Storage {
		t.Fatal("an unschedulable pod must NOT open a storage breaker")
	}
	if !strings.Contains(got.Message, "0/5 nodes are available") {
		t.Fatalf("message should quote the scheduler verbatim, got %q", got.Message)
	}
}

func assertImagePullFailureIsNotStorage(t *testing.T) {
	pod := podAt(30*time.Minute, corev1.PodPending,
		cond(corev1.PodScheduled, corev1.ConditionTrue, "", ""),
		// Deliberately ALSO false: a pod stuck pulling can report this, and
		// the image reason must win so a slow registry is never reported as
		// a bad volume.
		cond(corev1.PodReadyToStartContainers, corev1.ConditionFalse, "", ""),
	)
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
			Reason: "ImagePullBackOff", Message: "back-off pulling image",
		}},
	}}
	got := classifyStuckPod(pod)
	if got.Reason != ReasonImageUnavailable {
		t.Fatalf("reason = %q, want %q", got.Reason, ReasonImageUnavailable)
	}
	if got.Storage {
		t.Fatal("an image pull failure must NOT open a storage breaker")
	}
}

func assertMissingConfigMapNotFiledAsImageProblem(t *testing.T) {
	pod := podAt(30*time.Minute, corev1.PodPending,
		cond(corev1.PodScheduled, corev1.ConditionTrue, "", ""),
		cond(corev1.PodReadyToStartContainers, corev1.ConditionTrue, "", ""),
	)
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
			Reason: "CreateContainerConfigError", Message: "configmap not found",
		}},
	}}
	got := classifyStuckPod(pod)
	if got.Reason != ReasonNotStarted {
		t.Fatalf("reason = %q, want %q — a wiring problem must not be reported as a registry one",
			got.Reason, ReasonNotStarted)
	}
	if got.Storage {
		t.Fatal("a config error must NOT open a storage breaker")
	}
}

func assertUnclassifiablePodSaysSoHonestly(t *testing.T) {
	got := classifyStuckPod(podAt(30*time.Minute, corev1.PodPending))
	if got.Reason != ReasonNotStarted {
		t.Fatalf("reason = %q, want %q", got.Reason, ReasonNotStarted)
	}
	if got.Storage {
		t.Fatal("an unclassified failure must NOT be attributed to storage")
	}
}

// A message reading only "deadline exceeded" would reproduce the outage this
// whole mechanism exists to end, so the evidence is pinned.
func TestClassifyStuckPodCarriesEvidence(t *testing.T) {
	got := classifyStuckPod(podAt(30*time.Minute, corev1.PodPending,
		cond(corev1.PodReadyToStartContainers, corev1.ConditionFalse,
			"ContainersNotReady", "Waiting for volume share to be available"),
	))
	if !strings.Contains(got.Message, "Waiting for volume share to be available") {
		t.Fatalf("the kubelet's message must survive verbatim, got %q", got.Message)
	}
	if !strings.Contains(got.Message, "ContainersNotReady") {
		t.Fatalf("the condition reason must survive, got %q", got.Message)
	}
}

// multi-repo-workspace task 4.4: a workspace-sync clone failure (or any
// other ordinary init container exiting non-zero) is a terminated-state
// failure, distinct from the Waiting-state cases above, and it must name
// the container and carry the kubelet's own message.
func assertAFailedInitContainerNamesItself(t *testing.T) {
	pod := podAt(time.Minute, corev1.PodFailed,
		cond(corev1.PodScheduled, corev1.ConditionTrue, "", ""),
	)
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{
		Name: "workspace-sync",
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			ExitCode: 1, Message: `repository "infra": clone failed: authentication required`,
		}},
	}}
	got := classifyStuckPod(pod)
	if got.Reason != ReasonInitContainerFailed {
		t.Fatalf("reason = %q, want %q", got.Reason, ReasonInitContainerFailed)
	}
	if got.Storage {
		t.Fatal("an init container failure must NOT open a storage breaker")
	}
	if !strings.Contains(got.Message, "workspace-sync") {
		t.Fatalf("message must name the failing container, got %q", got.Message)
	}
	if !strings.Contains(got.Message, `repository "infra": clone failed: authentication required`) {
		t.Fatalf("message must carry the container's own termination message verbatim, got %q", got.Message)
	}
}

// A completed init container must never be blamed for a pod that has not
// started for some OTHER reason.
func assertACleanInitContainerIsNotBlamed(t *testing.T) {
	pod := podAt(30*time.Minute, corev1.PodPending,
		cond(corev1.PodScheduled, corev1.ConditionTrue, "", ""),
	)
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{
		Name:  "workspace-sync",
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}},
	}}
	got := classifyStuckPod(pod)
	if got.Reason == ReasonInitContainerFailed {
		t.Fatal("an init container that exited 0 must not be reported as a failure")
	}
}

// initContainerFailure falls back to the Terminated state's Reason when the
// container left no Message of its own (OOMKilled and a signal kill are the
// ordinary case: the kubelet names the cause in Reason, never Message).
func TestInitContainerFailureFallsBackToReasonWhenMessageIsEmpty(t *testing.T) {
	pod := &corev1.Pod{}
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{
		Name: "workspace-sync",
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			ExitCode: 137, Message: "", Reason: "OOMKilled",
		}},
	}}
	name, message, ok := initContainerFailure(pod)
	if !ok {
		t.Fatal("expected a failure to be reported")
	}
	if name != "workspace-sync" {
		t.Fatalf("name = %q, want %q", name, "workspace-sync")
	}
	if message != "OOMKilled" {
		t.Fatalf("message = %q, want the Reason fallback %q", message, "OOMKilled")
	}
}

func TestWorkerEverRan(t *testing.T) {
	cases := []struct {
		name string
		pod  *corev1.Pod
		want bool
	}{
		{"no container statuses at all: the init container failed first", &corev1.Pod{}, false},
		{"worker waiting: not yet created", &corev1.Pod{Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "harness", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{}},
			}},
		}}, false},
		{"worker running", &corev1.Pod{Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "harness", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			}},
		}}, true},
		{"worker terminated: it ran and then exited", &corev1.Pod{Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "harness", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1}},
			}},
		}}, true},
		// A sidecar listed before the worker (egress-proxy, context-sync) must
		// be skipped rather than mistaken for it — the loop keeps scanning
		// past a non-matching name instead of answering on the first entry.
		{"a sidecar before the worker is skipped, the worker after it is running", &corev1.Pod{Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "egress-proxy", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
				{Name: "harness", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
			},
		}}, true},
		// The same skip, but the worker never actually ran -- the sidecar
		// running must not itself count as the worker having run.
		{"only a sidecar ran, the worker is still waiting", &corev1.Pod{Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "context-sync", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
				{Name: "harness", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{}}},
			},
		}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := harnessEverRan(tc.pod); got != tc.want {
				t.Fatalf("harnessEverRan = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRuntimeStartBackoff(t *testing.T) {
	if got := runtimeStartBackoff(0); got != 0 {
		t.Fatalf("no failures must not back off, got %v", got)
	}
	if got := runtimeStartBackoff(1); got != runtimeStartBackoffBase {
		t.Fatalf("first failure = %v, want %v", got, runtimeStartBackoffBase)
	}
	if got := runtimeStartBackoff(2); got != 2*runtimeStartBackoffBase {
		t.Fatalf("second failure = %v, want %v", got, 2*runtimeStartBackoffBase)
	}
	// Must saturate rather than growing without bound: a recovery that goes
	// unnoticed for an hour is its own outage.
	if got := runtimeStartBackoff(50); got != runtimeStartBackoffMax {
		t.Fatalf("many failures = %v, want the cap %v", got, runtimeStartBackoffMax)
	}
}
