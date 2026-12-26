package handler

import (
	"context"
	"testing"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/runtimepod"
)

// TestResolveActingCoordinatorMatchesRuntimepod pins runtimepod's DUPLICATED
// resolution walk (design D-A) against the coordination rule's
// own Name half, on an identical member/root/pipeline-addressed fixture set
// — the same reverse-import constraint as DeriveCoordinatorToken.
func TestResolveActingCoordinatorMatchesRuntimepod(t *testing.T) {
	root := &agentopsv1alpha1.Conversation{}
	root.Name, root.Namespace = "root-1", "agent-ops"
	root.Spec.CoordinatorRef = &agentopsv1alpha1.ObjectRef{Name: "co-a"}

	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", "agent-ops"
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "root-1", Entry: "worker"}

	plain := &agentopsv1alpha1.Conversation{}
	plain.Name, plain.Namespace = "plain-1", "agent-ops"

	r, _ := coordFixture(t, root, member, plain)
	store := r.Conversations

	for _, fixture := range []*agentopsv1alpha1.Conversation{root, member, plain} {
		rec, _, err := store.Get(context.Background(), state.Key(fixture.Name))
		if err != nil {
			t.Fatal(err)
		}
		conv := &rec
		gotName, err := runtimepod.ResolveActingCoordinator(context.Background(), store, conv)
		if err != nil {
			t.Fatalf("runtimepod.ResolveActingCoordinator(%s): %v", conv.Name, err)
		}
		want, err := r.ResolveActingCoordinator(context.Background(), conv)
		if err != nil {
			t.Fatalf("the coordination rule(%s): %v", conv.Name, err)
		}
		if gotName != want.Name {
			t.Fatalf("%s: runtimepod resolved %q, coordination resolved %q", conv.Name, gotName, want.Name)
		}
	}
}
