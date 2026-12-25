package chat

import (
	"context"
	"testing"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/domain/addressing"
)

// conversation-naming/spec.md: "A task conversation's name hints at the
// addressed pipeline" — the object Name is built from the addressed
// pipeline's own name, never a random metadata.generateName suffix.
func TestCreateTaskConversationNamesTheAddressedPipeline(t *testing.T) {
	r, _, c := closeFixture(t, pipeline("deploy-notes", "prof-x", true))
	cmd, ok := addressing.Parse("/deploy-notes do the thing")
	if !ok {
		t.Fatal("parse failed")
	}
	if err := r.HandleCommand(context.Background(), nsChannel("c1", "slack"), cmd, "", "", ""); err != nil {
		t.Fatal(err)
	}
	var list agentopsv1alpha1.ConversationList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("want 1 conversation, got %d", len(list.Items))
	}
	if got := list.Items[0].Name; got != "task-deploy-notes" {
		t.Fatalf("name = %q, want task-deploy-notes", got)
	}
}
