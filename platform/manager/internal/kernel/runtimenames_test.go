package kernel

import "testing"

func TestRuntimeNamesAreTheOnesTheClusterAlreadyHolds(t *testing.T) {
	// These strings are read off live pods and claims: changing one orphans
	// what is already running, so they are pinned.
	for got, want := range map[string]string{
		PodName("fox-1"):    "agentops-conv-fox-1",
		LabelApp:            "app.kubernetes.io/name",
		LabelAppValue:       "agentops-runtime",
		LabelConversation:   "agentops.dev/conversation",
		LabelConversationID: "agentops.dev/conversation-id",
		PipelineClaimName("ha-ops", VolumeContext):   "agentops-ha-ops-context",
		PipelineClaimName("ha-ops", VolumeWorkspace): "agentops-ha-ops-workspace",
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
