package handler

import (
	"context"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// queueRouter is coordFixture with the conversations' input queue wired, so
// every input the router creates is submitted to it.
func queueRouter(t *testing.T, objs ...*agentopsv1alpha1.Conversation) *Router {
	t.Helper()
	clientObjs := make([]client.Object, 0, len(objs))
	for _, o := range objs {
		clientObjs = append(clientObjs, o)
	}
	r, _ := coordFixture(t, clientObjs...)
	r.Inputs = &inputqueue.Queue{Bus: memory.Open(), Conversations: r.Conversations}
	return r
}

// waitingOf lists a conversation's queued inputs and fails when the record
// still carries any.
func waitingOf(t *testing.T, r *Router, name string) []inputqueue.Waiting {
	t.Helper()
	rec, _, err := r.Conversations.Get(context.Background(), state.Key(name))
	if err != nil {
		t.Fatal(err)
	}
	if rec.HasLegacyInputs() {
		t.Fatalf("%s: the record must carry no input entry, got %+v", name, rec.LegacyPendingInputs())
	}
	waiting, err := r.Inputs.Waiting(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return waiting
}

func TestAMemberResultIsQueuedOnTheParentOnce(t *testing.T) {
	r := queueRouter(t, coordinatorRoot("root-1", "co-a"))
	member := &state.ConversationRecord{ID: "member-1", Name: "member-1", CausedBy: &state.Provenance{Parent: "root-1", Entry: "worker"}}

	for pass := 1; pass <= 2; pass++ {
		if err := r.AppendMemberResult(context.Background(), member, "member:member-1:r1", "disk is fine"); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
	}

	waiting := waitingOf(t, r, "root-1")
	if len(waiting) != 1 {
		t.Fatalf("a repeated member result must leave one input, got %+v", waiting)
	}
	item := waiting[0].Item
	if item.ID != "member:member-1:r1" || item.Payload != "disk is fine" || item.Origin == nil || item.Origin.Kind != state.OriginMember {
		t.Fatalf("input = %+v", item)
	}
}

func TestAClosedParentIsQueuedNothing(t *testing.T) {
	parent := coordinatorRoot("root-1", "co-a")
	parent.Status.Phase = agentopsv1alpha1.ConversationClosed
	r := queueRouter(t, parent)
	member := &state.ConversationRecord{ID: "member-1", Name: "member-1", CausedBy: &state.Provenance{Parent: "root-1", Entry: "worker"}}

	if err := r.AppendMemberResult(context.Background(), member, "member:member-1:r1", "late"); err != nil {
		t.Fatal(err)
	}
	if waiting := waitingOf(t, r, "root-1"); len(waiting) != 0 {
		t.Fatalf("a closed parent receives nothing, got %+v", waiting)
	}
}

func TestAManagerInputIsQueuedOnceUnderItsID(t *testing.T) {
	r := queueRouter(t, coordinatorRoot("root-1", "co-a"))

	for pass := 1; pass <= 2; pass++ {
		if err := r.AppendManagerInput(context.Background(), "root-1", "move-root-1-r1", "Your last turn ended without a move."); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
	}

	waiting := waitingOf(t, r, "root-1")
	if len(waiting) != 1 || waiting[0].Item.ID != "move-root-1-r1" || waiting[0].Item.Origin.Kind != state.OriginManager {
		t.Fatalf("one manager input expected, got %+v", waiting)
	}
}

func TestATypedCommandOpensAConversationWithItsFirstInputQueued(t *testing.T) {
	r := queueRouter(t)
	ch := nsChannel("chan-a", "tg")

	conv, err := r.CreateTaskConversation(context.Background(), ch, "look into the disks", "sam", "", nil, agentopsv1alpha1.AgentCapabilitySpec{})
	if err != nil {
		t.Fatal(err)
	}

	waiting := waitingOf(t, r, conv.Name)
	if len(waiting) != 1 {
		t.Fatalf("the command must open the conversation with one queued input, got %+v", waiting)
	}
	item := waiting[0].Item
	if item.Type != state.InputTask || item.Payload != "look into the disks" || item.Origin == nil || item.Origin.Sender != "sam" {
		t.Fatalf("input = %+v", item)
	}
}

func TestAChannelReplyIsQueuedOnItsConversation(t *testing.T) {
	r := queueRouter(t, boundConv("reply-1", "chan-a"))
	ch := nsChannel("chan-a", "tg")
	conv, err := r.conversation(context.Background(), "reply-1")
	if err != nil {
		t.Fatal(err)
	}

	if err := r.appendReplyInput(context.Background(), ch, conv, "also check memory", "sam"); err != nil {
		t.Fatal(err)
	}

	waiting := waitingOf(t, r, "reply-1")
	if len(waiting) != 1 || waiting[0].Item.Type != state.InputReply || waiting[0].Item.Payload != "also check memory" {
		t.Fatalf("one queued reply expected, got %+v", waiting)
	}
}
