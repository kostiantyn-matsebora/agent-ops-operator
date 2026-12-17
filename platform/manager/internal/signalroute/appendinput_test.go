package signalroute

import (
	"context"
	"errors"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state/kube"
)

// appendInputFixture builds the minimal Deps/claimant/record appendInput
// needs, mirroring budgetreset_test.go's own fixture.
func appendInputFixture(t *testing.T) (Deps, chat.Claimant, state.ConversationRecord) {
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
	claimant, err := chat.ResolveClaimant(ctx, c, "ns", "p")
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
	if _, _, createErr := store.Create(ctx, "root", state.ConversationRecord{Name: "root"}); createErr != nil {
		t.Fatal(createErr)
	}
	conv, _, err := store.Get(ctx, "root")
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{Reader: c, Conversations: store, Runs: runs, Blobs: kube.OpenBlobs(c, "ns"), Namespace: "ns", Bus: memory.Open()}
	return deps, claimant, conv
}

// TestAppendInputSubmitsToTheQueueNotTheRecord is task 3.1's own verify line
// for internal/signalroute/conversation.go's chat/signal lane: one call
// finds exactly one waiting input on "in.conversation", never a record
// append — appendInput no longer writes conv.Inputs at all (design
// conversation-inputs-on-convoy-queues D1/D2).
func TestAppendInputSubmitsToTheQueueNotTheRecord(t *testing.T) {
	ctx := context.Background()
	deps, claimant, conv := appendInputFixture(t)
	sig := &state.SignalRecord{Name: "sig-1", Kind: kindAlert, Payload: "disk full", SourceRef: "src-a"}

	if err := appendInput(ctx, deps, claimant, &conv, sig, state.InputJob); err != nil {
		t.Fatal(err)
	}

	queued, err := convinput.Waiting(ctx, deps.Bus, "root")
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 1 || queued[0].Type != state.InputJob {
		t.Fatalf("one waiting input expected, got %+v", queued)
	}

	got, _, err := deps.Conversations.Get(ctx, state.Key("root"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Inputs) != 0 { //nolint:staticcheck // asserting the deprecated field stays empty is the point of this test
		t.Fatalf("appendInput must never append to the record's own Inputs field, got %+v", got.Inputs) //nolint:staticcheck // same assertion
	}
}

// TestAppendInputTouchesLastActivityOnAnOrdinaryConversation guards the
// pod-recreation regression fixed in 9ed80bef (#537): appendInput used to
// write the record only when resetting Budget, which is nil for an
// ordinary (non-Coordinator-root) conversation — state.Mutate then saw a
// byte-identical record and skipped its own write, so the conversation
// reconciler's record-watch feed (internal/controller/feed.go) never fired
// and a pod-less conversation never got a replacement pod. LastActivity is
// now touched on every call regardless of Budget, which both forces the
// write and is the reconciler's own idle-window origin.
func TestAppendInputTouchesLastActivityOnAnOrdinaryConversation(t *testing.T) {
	ctx := context.Background()
	deps, claimant, conv := appendInputFixture(t)
	if conv.Budget != nil {
		t.Fatal("an ordinary conversation must start with no budget, or this test proves nothing")
	}
	sig := &state.SignalRecord{Name: "sig-1", Kind: kindAlert, Payload: "disk full", SourceRef: "src-a"}

	if err := appendInput(ctx, deps, claimant, &conv, sig, state.InputJob); err != nil {
		t.Fatal(err)
	}

	got, _, err := deps.Conversations.Get(ctx, state.Key("root"))
	if err != nil {
		t.Fatal(err)
	}
	if got.LastActivity == nil {
		t.Fatal("appendInput must touch LastActivity even with a nil Budget, or the record write is a no-op and the reconciler's feed never fires")
	}
}

// TestAppendInputDedupsOnThePayloadBlobKey is design D9: the input's own id
// is random for a signal-originated input, so the derived blob key
// (InputName(sig.Name, claimant)) is the idempotency key the bus dedups on,
// never the id. Calling appendInput twice for the SAME signal/claimant pair
// must leave exactly one queued message.
func TestAppendInputDedupsOnThePayloadBlobKey(t *testing.T) {
	ctx := context.Background()
	deps, claimant, _ := appendInputFixture(t)
	sig := &state.SignalRecord{Name: "sig-1", Kind: kindAlert, Payload: "disk full", SourceRef: "src-a"}

	for i := 0; i < 2; i++ {
		fresh, _, err := deps.Conversations.Get(ctx, state.Key("root"))
		if err != nil {
			t.Fatal(err)
		}
		if err := appendInput(ctx, deps, claimant, &fresh, sig, state.InputJob); err != nil {
			t.Fatal(err)
		}
	}

	queued, err := convinput.Waiting(ctx, deps.Bus, "root")
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 1 {
		t.Fatalf("the same signal delivered twice must leave exactly one queued input, got %d: %+v", len(queued), queued)
	}
}

// signalRouteSubmitFailingBus fails every Submit, forwarding everything
// else to the bus it wraps.
type signalRouteSubmitFailingBus struct{ commandbus.Bus }

var errSignalRouteSubmitBoom = errors.New("submit boom")

func (signalRouteSubmitFailingBus) Submit(context.Context, commandbus.SubmitRequest) (commandbus.Task, error) {
	return commandbus.Task{}, errSignalRouteSubmitBoom
}

// signalRouteUpdateFailingConversations fails every Update with a
// non-conflict error, so state.Mutate returns at once instead of retrying.
type signalRouteUpdateFailingConversations struct {
	state.Collection[state.ConversationRecord]
}

var errSignalRouteUpdateBoom = errors.New("update boom")

func (signalRouteUpdateFailingConversations) Update(context.Context, state.Key, state.Revision, state.ConversationRecord) (state.Revision, error) {
	return "", errSignalRouteUpdateBoom
}

// TestAppendInputPropagatesASubmitFailure covers appendInput's own
// convinput.Submit error wrap: a bus outage queuing a signal-originated
// input must fail the whole call, never be swallowed.
func TestAppendInputPropagatesASubmitFailure(t *testing.T) {
	ctx := context.Background()
	deps, claimant, conv := appendInputFixture(t)
	deps.Bus = signalRouteSubmitFailingBus{deps.Bus}
	sig := &state.SignalRecord{Name: "sig-1", Kind: kindAlert, Payload: "disk full", SourceRef: "src-a"}

	err := appendInput(ctx, deps, claimant, &conv, sig, state.InputJob)
	if !errors.Is(err, errSignalRouteSubmitBoom) {
		t.Fatalf("err = %v, want it wrapping the Submit failure", err)
	}
}

// TestAppendInputPropagatesAResetBudgetFailure covers appendInput's own
// state.Mutate error wrap, reached after a successful submit: the input is
// already queued, but the record's own LastActivity/budget touch fails and
// must be reported.
func TestAppendInputPropagatesAResetBudgetFailure(t *testing.T) {
	ctx := context.Background()
	deps, claimant, conv := appendInputFixture(t)
	deps.Conversations = signalRouteUpdateFailingConversations{deps.Conversations}
	sig := &state.SignalRecord{Name: "sig-1", Kind: kindAlert, Payload: "disk full", SourceRef: "src-a"}

	err := appendInput(ctx, deps, claimant, &conv, sig, state.InputJob)
	if !errors.Is(err, errSignalRouteUpdateBoom) {
		t.Fatalf("err = %v, want it wrapping the Update failure", err)
	}
	queued, waitErr := convinput.Waiting(ctx, deps.Bus, "root")
	if waitErr != nil {
		t.Fatal(waitErr)
	}
	if len(queued) != 1 {
		t.Fatalf("queued = %+v, want the submit to have gone through before the budget reset failed", queued)
	}
}
