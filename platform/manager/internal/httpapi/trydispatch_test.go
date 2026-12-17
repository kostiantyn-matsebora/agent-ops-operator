package httpapi

import (
	"context"
	"errors"
	"testing"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namespace"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/storagebreaker"
)

// dispatchFixture is a conversation plus profile that resolves far enough
// for tryDispatch to reach a real claim: no channel refs (dispatchBlocked
// stays false), no toolset bindings (effectiveTooling is a no-op), and no
// explicit runtime (contextForDispatch's own ResolveFor falls back to the
// bootstrap default rather than needing an AgentRuntime fixture at all).
// queueInput, when non-empty, is submitted onto conv-1's own
// "in.conversation" key before the Server is handed back, so tryDispatch has
// something real to claim.
func dispatchFixture(t *testing.T, queueInput string) (*Server, commandbus.Bus) {
	t.Helper()
	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "conv-1", "agent-ops"
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-1"}
	profile := &agentopsv1alpha1.AgentProfile{}
	profile.Name, profile.Namespace = "prof-1", "agent-ops"
	profile.Spec.Agent = "ha-engineer"
	profile.Spec.MaxTurns = 60

	objs := []client.Object{conv, profile}
	assignUIDs(objs)
	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).
		WithObjects(objs...).WithStatusSubresource(conv).Build()
	bus := memory.Open()
	s := &Server{
		Reader: c, Client: c, Conversations: testConversations(t, c, "agent-ops"), Runs: testRuns(t, c, "agent-ops"),
		Namespaces: namespace.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}, Activity: activity.New(64),
		Bus: bus,
	}
	if queueInput != "" {
		item := state.InputItem{ID: queueInput, Type: state.InputTask, Payload: "check vacuum"}
		if _, err := convinput.Submit(context.Background(), bus, "conv-1", queueInput, item); err != nil {
			t.Fatalf("submit: %v", err)
		}
	}
	return s, bus
}

// TestTryDispatchClaimsAndDispatchesAQueuedInput is the happy path every
// failure variant in this file is a deliberate departure from: a queued
// input is claimed off the bus, resolved into a work unit, and recorded as
// the conversation's new Inflight entry, carrying the claim's own task uid
// and lease token (design conversation-inputs-on-convoy-queues D4).
func TestTryDispatchClaimsAndDispatchesAQueuedInput(t *testing.T) {
	s, _ := dispatchFixture(t, "i1")
	unit, served, err := s.tryDispatch(context.Background(), workAsk{convo: "conv-1", pod: "pod-a", consumer: "pod-a", wait: 0})
	if err != nil || !served {
		t.Fatalf("tryDispatch: served=%v err=%v", served, err)
	}
	if unit.RunID == "" {
		t.Fatalf("a dispatched unit must carry a run id: %+v", unit)
	}

	var got agentopsv1alpha1.Conversation
	if err := s.Reader.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Inflight == nil || got.Status.Inflight.RunID != unit.RunID ||
		got.Status.Inflight.TaskUID == "" || got.Status.Phase != agentopsv1alpha1.ConversationWorking {
		t.Fatalf("the claim must be recorded as Inflight, Working, got %+v", got.Status)
	}
}

// TestTryDispatchReportsNothingToServeOnAnEmptyQueue proves a claim that
// finds nothing within its own wait budget returns the claim's own
// context.DeadlineExceeded/Canceled verbatim (tryDispatch's own doc comment)
// — never served, and it is handleWork, one layer up, that reads this
// specific error as "204, nothing to serve" rather than a genuine failure.
func TestTryDispatchReportsNothingToServeOnAnEmptyQueue(t *testing.T) {
	s, _ := dispatchFixture(t, "")
	_, served, err := s.tryDispatch(context.Background(), workAsk{convo: "conv-1", pod: "pod-a", consumer: "pod-a", wait: 0})
	if served || !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.Fatalf("an empty queue must answer context.DeadlineExceeded/Canceled, never served: served=%v err=%v", served, err)
	}
}

// TestTryDispatchPropagatesAContextResolutionFailure covers
// contextForDispatch's own ResolveFor-error propagation, and tryDispatch's
// own propagation of it: an explicitly named runtime that does not exist
// must fail the dispatch outright, never silently fall back.
func TestTryDispatchPropagatesAContextResolutionFailure(t *testing.T) {
	s, _ := dispatchFixture(t, "i1")
	var conv agentopsv1alpha1.Conversation
	if err := s.Reader.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &conv); err != nil {
		t.Fatal(err)
	}
	conv.Spec.RuntimeRef = &agentopsv1alpha1.ObjectRef{Name: "ghost"}
	if err := s.Client.Update(context.Background(), &conv); err != nil {
		t.Fatal(err)
	}

	_, served, err := s.tryDispatch(context.Background(), workAsk{convo: "conv-1", pod: "pod-a", consumer: "pod-a", wait: 0})
	if err == nil || served {
		t.Fatalf("an explicitly named, missing runtime must fail the dispatch: served=%v err=%v", served, err)
	}
}

// TestTryDispatchHoldsWithoutClaimingWhileTheStorageBreakerIsOpen covers
// contextForDispatch's own breaker-open branch and tryDispatch's hold
// branch: a conversation with a context to continue, while storage is
// unreachable, must hold rather than claim — the input stays on the queue,
// untouched, for a later poll once the breaker closes.
func TestTryDispatchHoldsWithoutClaimingWhileTheStorageBreakerIsOpen(t *testing.T) {
	s, bus := dispatchFixture(t, "i1")
	var conv agentopsv1alpha1.Conversation
	if err := s.Reader.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &conv); err != nil {
		t.Fatal(err)
	}
	// ContinuityPossible() (no AgentRuntime CR, fallback Config) answers true
	// only once the resolved config itself carries a context volume — a
	// snapshotted claim name is what the fallback case reads.
	conv.Spec.ContextClaimName = "ctx-pvc"
	if err := s.Client.Update(context.Background(), &conv); err != nil {
		t.Fatal(err)
	}
	conv.Status.RuntimeContextID = "ctx-1"
	if err := s.Client.Status().Update(context.Background(), &conv); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < storagebreaker.Threshold; i++ {
		s.breaker().Report()
	}

	_, served, err := s.tryDispatch(context.Background(), workAsk{convo: "conv-1", pod: "pod-a", consumer: "pod-a", wait: 0})
	if err != nil || served {
		t.Fatalf("a hold must never claim: served=%v err=%v", served, err)
	}

	waiting, err := convinput.Waiting(context.Background(), bus, "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(waiting) != 1 || waiting[0].ID != "i1" {
		t.Fatalf("the held input must stay on the queue, untouched: %+v", waiting)
	}
}

// TestTryDispatchRefusesABusWithNoKeyClaimer covers tryDispatch's own guard
// against a wired Bus implementation that does not support a key-scoped
// claim at all — a configuration error, never served.
type noKeyClaimBus struct{ commandbus.Bus }

func TestTryDispatchRefusesABusWithNoKeyClaimer(t *testing.T) {
	s, bus := dispatchFixture(t, "i1")
	s.Bus = noKeyClaimBus{bus}

	_, served, err := s.tryDispatch(context.Background(), workAsk{convo: "conv-1", pod: "pod-a", consumer: "pod-a", wait: 0})
	if err == nil || served {
		t.Fatalf("a bus with no key-scoped claim must refuse, never serve: served=%v err=%v", served, err)
	}
}

// TestTryDispatchFailsTheClaimWithShortBackoffOnADecodeFailure covers
// dispatchClaimedInput's own decode-error wrap, tryDispatch's propagation of
// a dispatch error through failClaimOnDispatchError, and that function's
// own non-conflict branch (a plain internal error, the bus's own Fail
// succeeding): a claimed task this manager cannot parse (a stale/foreign
// writer on the queue) must fail the claim for a short, retried backoff
// rather than crash — and the error itself must still surface.
func TestTryDispatchFailsTheClaimWithShortBackoffOnADecodeFailure(t *testing.T) {
	s, bus := dispatchFixture(t, "")
	if _, err := bus.Submit(context.Background(), commandbus.SubmitRequest{
		Queue: convinput.Queue, Key: "conv-1", CommandID: "garbage", Payload: []byte("not json"),
	}); err != nil {
		t.Fatalf("submit: %v", err)
	}

	_, served, err := s.tryDispatch(context.Background(), workAsk{convo: "conv-1", pod: "pod-a", consumer: "pod-a", wait: 0})
	if err == nil || served {
		t.Fatalf("an undecodable claim must fail, never serve: served=%v err=%v", served, err)
	}
}

// TestTryDispatchSwallowsAConflictOnceTheClaimIsFailed covers
// failClaimOnDispatchError's own conflict branch (code=conflict, the bus's
// own Fail succeeding reads as nil, never surfaced to the pod as a 500) and
// dispatchClaimedInput's own conflict-wrap recording the Inflight write —
// a lost optimistic-concurrency race on the Update is routine and retried
// on the next poll, not an error for this one.
func TestTryDispatchSwallowsAConflictOnceTheClaimIsFailed(t *testing.T) {
	s, bus := dispatchFixture(t, "i1")
	s.Conversations = conflictOnUpdateConversations{s.Conversations}

	unit, served, err := s.tryDispatch(context.Background(), workAsk{convo: "conv-1", pod: "pod-a", consumer: "pod-a", wait: 0})
	if err != nil || served {
		t.Fatalf("a swallowed conflict must read as 'not served', no error: served=%v err=%v unit=%+v", served, err, unit)
	}

	// The claim was failed with a short backoff, not left inflight: i1 is
	// still on the bus, present for the next poll to retry once the backoff
	// elapses, never lost to the lost race.
	lister, ok := bus.(commandbus.KeyLister)
	if !ok {
		t.Fatalf("bus %T has no ListKey", bus)
	}
	tasks, err := lister.ListKey(context.Background(), convinput.Queue, commandbus.Key("conv-1"))
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].State.Settled() {
		t.Fatalf("the failed claim must survive, unsettled, for a retry: %+v", tasks)
	}
}

// conflictOnUpdateConversations is a Conversations store whose Update always
// reports a lost compare-and-swap, every other call forwarded to the real
// store it wraps.
type conflictOnUpdateConversations struct {
	state.Collection[state.ConversationRecord]
}

func (conflictOnUpdateConversations) Update(context.Context, state.Key, state.Revision, state.ConversationRecord) (state.Revision, error) {
	return "", state.ErrConflict
}

// TestTryDispatchFailsTheClaimAndWrapsBothErrorsWhenTheBusCannotFailIt
// covers failClaimOnDispatchError's own "failErr != nil" branch: a dispatch
// failure the bus ALSO cannot record must surface both, never silently drop
// the second.
func TestTryDispatchFailsTheClaimAndWrapsBothErrorsWhenTheBusCannotFailIt(t *testing.T) {
	s, bus := dispatchFixture(t, "")
	if _, err := bus.Submit(context.Background(), commandbus.SubmitRequest{
		Queue: convinput.Queue, Key: "conv-1", CommandID: "garbage", Payload: []byte("not json"),
	}); err != nil {
		t.Fatalf("submit: %v", err)
	}
	s.Bus = failingFailWorkBus{bus}

	_, served, err := s.tryDispatch(context.Background(), workAsk{convo: "conv-1", pod: "pod-a", consumer: "pod-a", wait: 0})
	if err == nil || served {
		t.Fatalf("served=%v err=%v, want an error naming both failures", served, err)
	}
	if !errors.Is(err, errWorkDoneQueueBoom) {
		t.Fatalf("the bus's own failure to fail the claim must still surface: %v", err)
	}
}

// TestTryDispatchFailsTheClaimOnAResolverFailure covers
// dispatchClaimedInput's own dispatch.NextForItem error-wrap: an input of a
// type NextForItem's own closed switch refuses must fail the claim, the
// same short-backoff path a decode failure takes.
func TestTryDispatchFailsTheClaimOnAResolverFailure(t *testing.T) {
	s, bus := dispatchFixture(t, "")
	item := state.InputItem{ID: "i1", Type: "not-a-real-type", Payload: "x"}
	if _, err := convinput.Submit(context.Background(), bus, "conv-1", "i1", item); err != nil {
		t.Fatalf("submit: %v", err)
	}

	_, served, err := s.tryDispatch(context.Background(), workAsk{convo: "conv-1", pod: "pod-a", consumer: "pod-a", wait: 0})
	if err == nil || served {
		t.Fatalf("an input type NextForItem refuses must fail the claim, never serve: served=%v err=%v", served, err)
	}
}

// TestHandleWorkDoneHoldsAClaimForRedeliveryOnContextUnavailable covers
// holdClaimForRedelivery's own success path (the bus's own Fail succeeding)
// end to end through the /work/done handler: a run reporting its context
// unreachable while the storage breaker is open must hold its claim rather
// than settle it, so the SAME input redelivers once storage recovers.
func TestHandleWorkDoneHoldsAClaimForRedeliveryOnContextUnavailable(t *testing.T) {
	s, bus, task := claimedInflightServer(t)
	for i := 0; i < storagebreaker.Threshold; i++ {
		s.breaker().Report()
	}

	rec := postWorkDone(t, s, map[string]any{
		"convo": "conv-1", "runId": "r1", "status": "succeeded", "result": "done",
		"continuity": ContinuityUnavailable,
	})
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	got, err := bus.GetTask(context.Background(), task.UID)
	if err != nil {
		t.Fatalf("a held claim must still exist on the bus for redelivery: %v", err)
	}
	if got.State.Settled() {
		t.Fatalf("a held claim must not be settled, got state %s", got.State)
	}
}
