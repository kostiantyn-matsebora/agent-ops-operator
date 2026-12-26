package kernel

import "strings"

// PodSpecView is the console's read of a pod/deployment spec: images, and
// nothing else. Image DIGESTS come from pod status, not spec, because the spec
// carries whatever tag was written and the status carries what actually ran.
type PodSpecView struct {
	Containers []struct {
		Name  string `json:"name"`
		Image string `json:"image"`
		Env   []struct {
			Name  string `json:"name"`
			Value string `json:"value,omitempty"`
		} `json:"env,omitempty"`
	} `json:"containers"`
	NodeName string `json:"nodeName,omitempty"`
}

type PodStatusView struct {
	Phase             string `json:"phase,omitempty"`
	Reason            string `json:"reason,omitempty"`
	Message           string `json:"message,omitempty"`
	ContainerStatuses []struct {
		Name         string `json:"name"`
		Ready        bool   `json:"ready"`
		RestartCount int    `json:"restartCount"`
		ImageID      string `json:"imageID,omitempty"`
		State        map[string]struct {
			Reason  string `json:"reason,omitempty"`
			Message string `json:"message,omitempty"`
		} `json:"state,omitempty"`
	} `json:"containerStatuses,omitempty"`
	Conditions []Condition `json:"conditions,omitempty"`
}

type DeploySpecView struct {
	Replicas *int32 `json:"replicas,omitempty"`
	Template struct {
		Spec PodSpecView `json:"spec"`
	} `json:"template"`
}

type DeployStatusView struct {
	Replicas          int32 `json:"replicas,omitempty"`
	ReadyReplicas     int32 `json:"readyReplicas,omitempty"`
	AvailableReplicas int32 `json:"availableReplicas,omitempty"`
}

// PodProblem names why a pod is not serving, or "" when it is fine. Waiting and
// terminated states both matter: ImagePullBackOff and CrashLoopBackOff are the
// two an operator most needs, and they live in different halves of the state.
func PodProblem(ps PodStatusView) string { //nolint:cyclop,gocognit // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	if ps.Phase == "Failed" || ps.Phase == "Unknown" {
		return strings.TrimSpace(ps.Phase + " " + ps.Reason + " " + ps.Message)
	}
	for _, cs := range ps.ContainerStatuses {
		for state, detail := range cs.State {
			if state == "running" {
				continue
			}
			if detail.Reason != "" && detail.Reason != "Completed" {
				return cs.Name + ": " + detail.Reason
			}
		}
	}
	if ps.Phase == "Pending" {
		for _, c := range ps.Conditions {
			if c.Type == "PodScheduled" && c.Status == "False" {
				return "unschedulable: " + c.Reason
			}
		}
	}
	return ""
}

// PodHealth is the health of one pod from its phase and container state alone.
func PodHealth(pod *Object) Health {
	if PodProblem(Decode[PodStatusView](pod.Status)) != "" {
		return HealthBad
	}
	return HealthOK
}
