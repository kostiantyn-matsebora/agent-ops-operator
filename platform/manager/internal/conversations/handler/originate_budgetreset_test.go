package handler

import (
	"context"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/domain"

	conversationscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/claimants"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/kube"
)

// A recurrence signal is a ROOT input: it opens a fresh budget window on the
// coordinator root it lands on. Turns restart and the deadline moves to now plus
// its window, while the lifetime agent count is untouched.
func TestARecurrenceSignalResetsTheRootsBudget(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	pipe := &agentopsv1alpha1.Pipeline{}
	pipe.Namespace, pipe.Name = "ns", "p"
	pipe.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: "prof"}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&agentopsv1alpha1.Conversation{}).WithObjects(pipe).Build()
	claimant, err := claimants.ResolveClaimant(ctx, c, "ns", "p")
	if err != nil || claimant == nil {
		t.Fatalf("resolve claimant: %v, %v", claimant, err)
	}
	store, err := kube.Open(c, "ns", kube.ConversationLayout())
	if err != nil {
		t.Fatal(err)
	}
	runs, err := kube.OpenAppended(c, "ns", kube.RunsLayout())
	if err != nil {
		t.Fatal(err)
	}
	expired := time.Now().Add(-40 * time.Hour)
	rec := state.ConversationRecord{Name: "root", Budget: &state.ConversationBudget{
		MaxTurns: 10, Turns: 10, AgentsInvoked: 3, Deadline: &expired, DeadlineWindow: 2 * time.Hour,
	}}
	if _, _, err := store.Create(ctx, "root", rec); err != nil {
		t.Fatal(err)
	}
	conv, _, err := store.Get(ctx, "root")
	if err != nil {
		t.Fatal(err)
	}

	deps := Deps{Reader: c, Conversations: store, Runs: runs, Blobs: kube.OpenBlobs(c, "ns"), Namespace: "ns",
		Inputs: &inputqueue.Queue{Bus: memory.Open(), Conversations: store}}
	sig := &conversationscontract.OriginatingSignal{Name: "sig-1", Kind: domain.KindAlert, Payload: "tuya offline", SourceRef: "ha-logs"}
	if appendErr := appendInput(ctx, deps, inputDelivery{claimant: claimant, conv: &conv, sig: sig, inputType: state.InputRecurrence}); appendErr != nil {
		t.Fatal(appendErr)
	}

	got, _, err := store.Get(ctx, "root")
	if err != nil {
		t.Fatal(err)
	}
	if got.Budget.Turns != 0 || got.Budget.AgentsInvoked != 3 {
		t.Fatalf("turns reset, agentsInvoked kept, got %+v", got.Budget)
	}
	if !got.Budget.Deadline.After(time.Now().Add(time.Hour)) {
		t.Fatalf("the deadline must move to now + window, got %v", got.Budget.Deadline)
	}
}
