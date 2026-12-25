//nolint:staticcheck // the /state wire still lists the waiting inputs in the deprecated spec.inputs
package httpapi

import (
	"context"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// /state/conversations serves a conversation's queued inputs from the input
// queue, in order, beside what its record still carries — never from the
// record alone, since the record no longer holds them.
func TestTheStateReadListsTheInputsWaitingOnTheQueue(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).WithStatusSubresource(&agentopsv1alpha1.Conversation{}).Build()
	store := testConversations(t, c, "agent-ops")
	if _, _, err := store.Create(ctx, "conv-q", state.ConversationRecord{Name: "conv-q", ProfileRef: "p"}); err != nil {
		t.Fatal(err)
	}
	queue := &inputqueue.Queue{Bus: memory.Open(), Conversations: store}
	for _, id := range []string{"in-1", "in-2"} {
		if err := queue.Submit(ctx, "conv-q", id, state.InputItem{
			ID: id, Type: state.InputTask, Payload: "text " + id, ReceivedAt: time.Now(),
			Origin: &state.InputOrigin{Kind: state.OriginChannel, Name: "chan", Sender: "sam"},
		}, nil); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{Conversations: store, Runs: testRuns(t, c, "agent-ops"), Inputs: queue}

	one, err := s.getConversation(ConversationGetQuery{Name: "conv-q"})
	if err != nil {
		t.Fatal(err)
	}
	if got := one.Spec.Inputs; len(got) != 2 || got[0].ID != "in-1" || got[1].ID != "in-2" || got[1].Payload != "text in-2" ||
		got[0].Origin == nil || got[0].Origin.Sender != "sam" {
		t.Fatalf("GET /state/conversations/{name} must list the waiting inputs in order, got %+v", got)
	}

	list, err := s.listConversations(ConversationsListQuery{})
	if err != nil || len(list.Items) != 1 || len(list.Items[0].Spec.Inputs) != 2 {
		t.Fatalf("GET /state/conversations must list them too, got %+v, %v", list, err)
	}

	// A run in flight names its task and keeps its claim token off the wire.
	if _, err = queue.Claim(ctx, "conv-q", "pod"); err != nil {
		t.Fatal(err)
	}
	again, err := s.getConversation(ConversationGetQuery{Name: "conv-q"})
	if err != nil || len(again.Spec.Inputs) != 2 {
		t.Fatalf("the input a run holds is still listed until it is settled: %+v, %v", again.Spec.Inputs, err)
	}
}
