package handler

import (
	"context"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// An invoke queues the task as the new member's first input: on the conversation
// input queue, keyed by the member's name, never on its record.
func TestInvokeQueuesTheTaskOnTheMembersInputQueue(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "worker", Description: "does the work",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"},
	}
	caller := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, testCoordinator("co-a", entry), caller, testCapability("cap-worker", "profile-worker"), testProfile("profile-worker"))
	queue := &inputqueue.Queue{Bus: memory.Open(), Conversations: r.Conversations}
	r.Inputs, r.v.Inputs = queue, queue

	result, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "worker", "look into it")
	if err != nil {
		t.Fatalf("InvokeMember: %v", err)
	}

	member, _, err := r.Conversations.Get(context.Background(), state.Key(result.Member))
	if err != nil {
		t.Fatal(err)
	}
	if len(member.Inputs) != 0 {
		t.Fatalf("the member's record must carry no input entry, got %+v", member.Inputs)
	}
	waiting, err := queue.Waiting(context.Background(), result.Member)
	if err != nil || len(waiting) != 1 {
		t.Fatalf("the task must wait as the member's first input, got %v, %v", waiting, err)
	}
	item := waiting[0].Item
	if item.Payload != "look into it" || item.Origin == nil || item.Origin.Kind != state.OriginMember ||
		item.Origin.Name != caller.Name || item.Origin.Entry != "worker" {
		t.Fatalf("the task's origin must cross the causedBy edge, got %+v", item)
	}
}
