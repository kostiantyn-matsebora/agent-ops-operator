package controller

import (
	"context"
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
		// restartPolicy OnFailure: between attempts the container waits, and what
		// shows it ran is the attempt before.
		{"worker in back-off after a crash: it ran", &corev1.Pod{Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "harness", RestartCount: 2,
				State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
				LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1}},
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

func statusOf(name string, restarts int32, reason string, lastExit int32) corev1.ContainerStatus {
	cs := corev1.ContainerStatus{Name: name, RestartCount: restarts}
	if reason != "" {
		cs.State.Waiting = &corev1.ContainerStateWaiting{Reason: reason}
	} else {
		cs.State.Running = &corev1.ContainerStateRunning{}
	}
	if restarts > 0 {
		cs.LastTerminationState.Terminated = &corev1.ContainerStateTerminated{ExitCode: lastExit, Reason: "Error"}
	}
	return cs
}

// restartPolicy OnFailure keeps a pod whose container keeps crashing in phase
// Running, so the crash loop has to be read off the container statuses.
func TestCrashLoopingContainer(t *testing.T) {
	cases := []struct {
		name string
		cs   []corev1.ContainerStatus
		want string // the container, "" for none
	}{
		{"a harness in back-off past the threshold", []corev1.ContainerStatus{statusOf("harness", 3, "CrashLoopBackOff", 1)}, "harness"},
		{"an input-consumer in back-off past the threshold", []corev1.ContainerStatus{
			statusOf("harness", 0, "", 0), statusOf("input-consumer", 5, "CrashLoopBackOff", 1)}, "input-consumer"},
		{"one restart is the design, a killed consumer reattaches", []corev1.ContainerStatus{statusOf("input-consumer", 1, "CrashLoopBackOff", 137)}, ""},
		{"restarted often but running now", []corev1.ContainerStatus{statusOf("harness", 9, "", 1)}, ""},
		{"a sidecar in back-off is the start deadline's case", []corev1.ContainerStatus{statusOf("egress-proxy", 9, "CrashLoopBackOff", 1)}, ""},
		{"waiting for another reason", []corev1.ContainerStatus{statusOf("harness", 4, "ImagePullBackOff", 1)}, ""},
		{"nothing reported yet", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pod := &corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: tc.cs}}
			name, detail, ok := crashLoopingContainer(pod)
			if ok != (tc.want != "") || name != tc.want {
				t.Fatalf("crashLoopingContainer = %q, %v, want %q", name, ok, tc.want)
			}
			if ok && !strings.Contains(detail, "CrashLoopBackOff") {
				t.Fatalf("evidence %q does not name the kubelet's reason", detail)
			}
		})
	}
}

func TestPodExitedIncludesACrashLoopingPodInPhaseRunning(t *testing.T) {
	loop := &corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodRunning,
		ContainerStatuses: []corev1.ContainerStatus{statusOf("harness", 4, "CrashLoopBackOff", 1)}}}
	healthy := &corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodRunning,
		ContainerStatuses: []corev1.ContainerStatus{statusOf("harness", 1, "", 1)}}}
	if !podExited(context.Background(), loop) {
		t.Fatal("a crash-looping pod must be treated as exited")
	}
	if podExited(context.Background(), healthy) {
		t.Fatal("a pod whose harness restarted once and runs again is not over")
	}
	for _, ph := range []corev1.PodPhase{corev1.PodSucceeded, corev1.PodFailed} {
		if !podExited(context.Background(), &corev1.Pod{Status: corev1.PodStatus{Phase: ph}}) {
			t.Fatalf("%s must still read as exited", ph)
		}
	}
}

// An init container the kubelet restarts in place leaves the pod Pending in
// back-off, where phase Failed used to be: it is still a start failure.
func TestInitContainerFailureReadsARestartedInitContainer(t *testing.T) {
	always := corev1.ContainerRestartPolicyAlways
	failedOnce := corev1.ContainerStatus{Name: "workspace-sync", RestartCount: 1,
		State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
		LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 128, Message: "clone failed"}}}
	pod := &corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodPending,
		InitContainerStatuses: []corev1.ContainerStatus{failedOnce}}}
	name, msg, ok := initContainerFailure(pod)
	if !ok || name != "workspace-sync" || msg != "clone failed" {
		t.Fatalf("initContainerFailure = %q %q %v, want the clone's own message", name, msg, ok)
	}
	if !startFailedEarly(pod) {
		t.Fatal("a pod in init back-off is a start failure")
	}

	recovered := failedOnce
	recovered.State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}}
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{recovered}
	if _, _, ok := initContainerFailure(pod); ok {
		t.Fatal("an init container that failed once and then succeeded is not a failure")
	}

	sidecar := corev1.ContainerStatus{Name: "egress-proxy", RestartCount: 3,
		State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
		LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1}}}
	pod = &corev1.Pod{
		Spec:   corev1.PodSpec{InitContainers: []corev1.Container{{Name: "egress-proxy", RestartPolicy: &always}}},
		Status: corev1.PodStatus{InitContainerStatuses: []corev1.ContainerStatus{sidecar}},
	}
	if _, _, ok := initContainerFailure(pod); ok {
		t.Fatal("a native sidecar is restarted by design; its crash is the start deadline's case")
	}
}
