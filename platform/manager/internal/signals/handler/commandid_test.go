package handler

import (
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/contract"
)

// TestIngestSignalCommandIDDerivesFromSignalIDWhenPresentElseFresh pins
// publish.go's own dedup-key contract (design D-1), which every Submit-level
// dedup assertion in publish_test.go and signals_test.go relies on: a
// signalId always derives the SAME CommandID scoped to its source, and a
// signal with none never collides with any other accept of it.
func TestIngestSignalCommandIDDerivesFromSignalIDWhenPresentElseFresh(t *testing.T) {
	a := commandID("src-a", &contract.NormalizedSignal{SignalID: "m-1"})
	if a != commandID("src-a", &contract.NormalizedSignal{SignalID: "m-1"}) {
		t.Fatal("the same source+signalId must always derive the same CommandID")
	}
	if a == commandID("src-b", &contract.NormalizedSignal{SignalID: "m-1"}) {
		t.Fatal("two sources must never collide on one signalId")
	}
	if a == commandID("src-a", &contract.NormalizedSignal{SignalID: "m-2"}) {
		t.Fatal("two signalIds must never collide")
	}
	noID1 := commandID("src-a", &contract.NormalizedSignal{})
	noID2 := commandID("src-a", &contract.NormalizedSignal{})
	if noID1 == noID2 {
		t.Fatal("a signal with no signalId must get a fresh CommandID every call, never reused")
	}
}
