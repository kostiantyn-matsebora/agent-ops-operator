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

// queueDeps builds the originator's dependencies over a fake client with the
// input queue wired, and a conversation named "root" to deliver to.
func queueDeps(t *testing.T) (Deps, claimants.Claimant, state.ConversationRecord) {
	t.Helper()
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
	if _, _, err = store.Create(ctx, "root", rec); err != nil {
		t.Fatal(err)
	}
	conv, _, err := store.Get(ctx, "root")
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{
		Reader: c, Conversations: store, Runs: runs, Blobs: kube.OpenBlobs(c, "ns"), Namespace: "ns",
		Inputs: &inputqueue.Queue{Bus: memory.Open(), Conversations: store},
	}
	return deps, claimant, conv
}

// A chat signal's message is queued, not appended to the record, and the same
// signal delivered twice (it is at-least-once) leaves ONE input: the blob key is
// the command id.
func TestASignalIsQueuedOnceAndNotAppendedToTheRecord(t *testing.T) {
	ctx := context.Background()
	deps, claimant, conv := queueDeps(t)
	sig := &conversationscontract.OriginatingSignal{Name: "sig-1", Kind: domain.KindAlert, Payload: "tuya offline", SourceRef: "ha-logs"}
	deliver := inputDelivery{claimant: claimant, conv: &conv, sig: sig, inputType: state.InputRecurrence}

	for pass := 1; pass <= 2; pass++ {
		if err := appendInput(ctx, deps, deliver); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
	}

	waiting, err := deps.Inputs.Waiting(ctx, "root")
	if err != nil || len(waiting) != 1 {
		t.Fatalf("the same signal delivered twice must leave one waiting input, got %v, %v", waiting, err)
	}
	if want := state.Key(InputName("sig-1", claimantRef(claimant))); waiting[0].Item.PayloadRef != want {
		t.Fatalf("the input must carry its payload ref %q, got %+v", want, waiting[0].Item)
	}
	got, _, err := deps.Conversations.Get(ctx, "root")
	if err != nil {
		t.Fatal(err)
	}
	if got.HasLegacyInputs() {
		t.Fatalf("the record must carry no input entry, got %+v", got.LegacyPendingInputs())
	}
	// The root input still opens a fresh budget window, in the record write
	// beside the submit.
	if got.Budget.Turns != 0 || got.Budget.AgentsInvoked != 3 || !got.Budget.Deadline.After(time.Now().Add(time.Hour)) {
		t.Fatalf("the budget window must reset beside the submit, got %+v", got.Budget)
	}
	if got.LastActivity == nil {
		t.Fatal("the submit must wake the reconciler by writing the record")
	}
}

// Once a run consumed the input and the queue let it go, a redelivery of the
// signal is still recognised by the run history, so it is not queued twice.
func TestADeliveredSignalIsNotQueuedAgainAfterItsRunRecordedIt(t *testing.T) {
	ctx := context.Background()
	deps, claimant, conv := queueDeps(t)
	sig := &conversationscontract.OriginatingSignal{Name: "sig-2", Kind: domain.KindAlert, Payload: "again", SourceRef: "ha-logs"}
	blobKey := InputName("sig-2", claimantRef(claimant))
	if err := deps.Runs.Append(ctx, "root", state.Run{
		RunID: "r1", Inputs: []state.RecordedInput{{PayloadRef: state.Key(blobKey)}},
	}); err != nil {
		t.Fatal(err)
	}

	if err := appendInput(ctx, deps, inputDelivery{claimant: claimant, conv: &conv, sig: sig, inputType: state.InputRecurrence}); err != nil {
		t.Fatal(err)
	}
	if n, err := deps.Inputs.Pending(ctx, "root"); err != nil || n != 0 {
		t.Fatalf("a signal a run already recorded must not be queued again: %d, %v", n, err)
	}
}
