package handler

import (
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/domain"
)

// The pod's own status, read as the plain facts the start rules take. The rules
// themselves — the deadline, the backoff, the classification and its reasons —
// are domain's; this is the one place a corev1.Pod is read for them.

// PodStarted reports whether a runtime pod has got far enough that the start
// deadline no longer applies. Succeeded and Failed count: both are handled by
// the existing exit reaping, and a pod that ran and exited did start.
func PodStarted(pod *corev1.Pod) bool {
	phase := pod.Status.Phase
	return phase == corev1.PodRunning || phase == corev1.PodSucceeded || phase == corev1.PodFailed
}

// RuntimeStartOverdue reports whether a pod that has not started is past its
// deadline (domain.StartOverdue, measured from the pod's creation).
func RuntimeStartOverdue(pod *corev1.Pod, deadline time.Duration, now time.Time) bool {
	if PodStarted(pod) {
		return false
	}
	return domain.StartOverdue(pod.CreationTimestamp.Time, deadline, now)
}

// WorkerEverRan reports whether the pod's agent container reached Running
// at least once. A pod can fail (phase Failed, RestartPolicy: Never) before
// the agent container is ever created — an init container failing first,
// the workspace-sync clone among them — and that is a START failure, not a
// worker crash, however the pod's overall phase reads.
func WorkerEverRan(pod *corev1.Pod) bool {
	for i := range pod.Status.ContainerStatuses {
		cs := &pod.Status.ContainerStatuses[i]
		if cs.Name != domain.WorkerContainerName {
			continue
		}
		return cs.State.Running != nil || cs.State.Terminated != nil
	}
	return false
}

// ClassifyStuckPod reads a pod's own status for why it has not started.
func ClassifyStuckPod(pod *corev1.Pod) domain.StartFailure {
	return domain.ClassifyStuckPod(startFacts(pod))
}

// startFacts reduces a pod to what the classification reads.
func startFacts(pod *corev1.Pod) domain.StartFacts {
	return domain.StartFacts{
		NotScheduled:    failingCondition(pod, corev1.PodScheduled),
		NotReadyToStart: failingCondition(pod, corev1.PodReadyToStartContainers),
		InitContainers:  containerFacts(pod.Status.InitContainerStatuses),
		Containers:      containerFacts(pod.Status.ContainerStatuses),
	}
}

// failingCondition is a pod condition's evidence when it is present AND False,
// and nil otherwise: an absent condition and a true one say nothing here.
func failingCondition(pod *corev1.Pod, t corev1.PodConditionType) *domain.Evidence {
	for i := range pod.Status.Conditions {
		c := &pod.Status.Conditions[i]
		if c.Type == t {
			if c.Status != corev1.ConditionFalse {
				return nil
			}
			return &domain.Evidence{Reason: c.Reason, Message: c.Message}
		}
	}
	return nil
}

func containerFacts(statuses []corev1.ContainerStatus) []domain.ContainerFacts {
	out := make([]domain.ContainerFacts, 0, len(statuses))
	for i := range statuses {
		cs := &statuses[i]
		f := domain.ContainerFacts{Name: cs.Name}
		if w := cs.State.Waiting; w != nil {
			f.Waiting = &domain.Waiting{Reason: w.Reason, Message: w.Message}
		}
		if t := cs.State.Terminated; t != nil {
			f.Terminated = &domain.Terminated{ExitCode: t.ExitCode, Reason: t.Reason, Message: t.Message}
		}
		out = append(out, f)
	}
	return out
}
