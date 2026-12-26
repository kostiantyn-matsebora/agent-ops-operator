package domain

import (
	"strings"
	"testing"
	"time"
)

func TestStartBackoff(t *testing.T) {
	if got := StartBackoff(0); got != 0 {
		t.Fatalf("no failures must not back off, got %v", got)
	}
	if got := StartBackoff(1); got != runtimeStartBackoffBase {
		t.Fatalf("first failure = %v, want %v", got, runtimeStartBackoffBase)
	}
	if got := StartBackoff(2); got != 2*runtimeStartBackoffBase {
		t.Fatalf("second failure = %v, want %v", got, 2*runtimeStartBackoffBase)
	}
	// Must saturate rather than growing without bound: a recovery that goes
	// unnoticed for an hour is its own outage.
	if got := StartBackoff(50); got != runtimeStartBackoffMax {
		t.Fatalf("many failures = %v, want the cap %v", got, runtimeStartBackoffMax)
	}
}

func TestStartOverdueIsMeasuredFromCreation(t *testing.T) {
	now := time.Now()
	created := now.Add(-30 * time.Minute)
	if !StartOverdue(created, DefaultRuntimeStartDeadline, now) {
		t.Fatal("a pod that never started is overdue past the deadline")
	}
	if StartOverdue(now.Add(-DefaultRuntimeStartDeadline), DefaultRuntimeStartDeadline, now) {
		t.Fatal("exactly at the deadline is not yet past it")
	}
}

// Only the volume case is storage-attributable, and it is chosen by the pod's
// own condition rather than inferred from an image or a schedule failure.
func TestClassifyOnlyAVolumeFailureIsStorage(t *testing.T) {
	cases := map[string]struct {
		facts  StartFacts
		reason string
		store  bool
	}{
		"volume":   {StartFacts{NotReadyToStart: &Evidence{Reason: "ContainersNotInitialized"}}, ReasonVolumeUnavailable, true},
		"schedule": {StartFacts{NotScheduled: &Evidence{Reason: "Unschedulable"}}, ReasonUnschedulable, false},
		"image": {StartFacts{Containers: []ContainerFacts{{Name: "worker", Waiting: &Waiting{Reason: "ErrImagePull"}}}},
			ReasonImageUnavailable, false},
		"init": {StartFacts{InitContainers: []ContainerFacts{{Name: "workspace-sync", Terminated: &Terminated{ExitCode: 2, Message: "boom"}}}},
			ReasonInitContainerFailed, false},
		"nothing": {StartFacts{}, ReasonNotStarted, false},
	}
	for name, tc := range cases {
		got := ClassifyStuckPod(tc.facts)
		if got.Reason != tc.reason || got.Storage != tc.store {
			t.Errorf("%s: got %+v, want reason %q storage %v", name, got, tc.reason, tc.store)
		}
	}
}

func TestClassifyNamesAStuckMediationContainerAndTheWaitingReasons(t *testing.T) {
	got := ClassifyStuckPod(StartFacts{
		NotReadyToStart: &Evidence{Reason: "r", Message: " m "},
		InitContainers:  []ContainerFacts{{Name: EgressProxyContainer, Waiting: &Waiting{Reason: "PodInitializing"}}},
	})
	for _, want := range []string{"[r]: m", "egress-proxy", "PodInitializing"} {
		if !strings.Contains(got.Message, want) {
			t.Errorf("message %q lacks %q", got.Message, want)
		}
	}
}
