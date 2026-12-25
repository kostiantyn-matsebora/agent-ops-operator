package handler

import (
	"strings"
	"testing"
)

// validObjectName moved from publish_test.go, alongside the test it now
// serves.
func validObjectName(name string) bool {
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// TestSignalNameFromTaskIsDeterministicDistinctAndValid replaces
// TestGeneratedSignalNamesSortInPublishOrderAndAreValid (publish_test.go):
// generatedSignalName/generatedTimeLen/generatedSuffixLen no longer exist
// (design D-6) — mirrors api/v1alpha1's own
// TestSignalNameForIsDeterministicSourceScopedAndBounded for the shape
// check, since SignalNameFor and SignalNameFromTask share one scheme
// (sig-<32 hex>), just hashing a different input.
func TestSignalNameFromTaskIsDeterministicDistinctAndValid(t *testing.T) {
	a := SignalNameFromTask("task-uid-1")
	if a != SignalNameFromTask("task-uid-1") {
		t.Fatal("deterministic: the same task UID must always derive the same name")
	}
	if a == SignalNameFromTask("task-uid-2") {
		t.Fatal("two different task UIDs must derive different names")
	}
	if len(a) != len("sig-")+32 || !strings.HasPrefix(a, "sig-") {
		t.Fatalf("name %q is not sig-<32 hex>", a)
	}
	if !validObjectName(a) {
		t.Fatalf("%q is not a valid object name", a)
	}
}
