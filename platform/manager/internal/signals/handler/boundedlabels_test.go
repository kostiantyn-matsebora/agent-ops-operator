package handler

import (
	"fmt"
	"testing"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

func TestBoundedLabelsKeepsTheReservedSurfaceLabel(t *testing.T) {
	in := map[string]string{agentopsv1alpha1.LabelChatChannel: "c"}
	for i := 0; i < agentopsv1alpha1.MaxSignalLabels+5; i++ {
		in[fmt.Sprintf("a-%03d", i)] = "v"
	}
	out := boundedLabels(in)
	if len(out) != agentopsv1alpha1.MaxSignalLabels || out[agentopsv1alpha1.LabelChatChannel] != "c" {
		t.Fatalf("the reserved label must survive the cap: %d %v", len(out), out[agentopsv1alpha1.LabelChatChannel])
	}
}

// validObjectName and the test of the generated-name scheme moved to
// ingesttask_test.go — generatedSignalName/generatedTimeLen/generatedSuffixLen
// no longer exist (async-signal-ingest D-6): a signal with no signalId is
// now named via signalNameFromTask, tested there as
// TestSignalNameFromTaskIsDeterministicDistinctAndValid.
