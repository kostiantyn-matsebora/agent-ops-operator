package httpapi

import (
	"context"
	"errors"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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

// errWorkDoneQueueBoom is the deliberate failure every fake bus below
// reports, standing in for a transient bus/store outage distinct from the
// bus's own ErrLeaseLost (a benign duplicate the handler must never wrap as
// an error).
var errWorkDoneQueueBoom = errors.New("queue boom")

// failingSettleWorkBus is a commandbus.Bus whose Settle always fails with a
// non-ErrLeaseLost error, every other call forwarded to the real bus it
// wraps.
type failingSettleWorkBus struct{ commandbus.Bus }

func (failingSettleWorkBus) Settle(context.Context, string, string) error {
	return errWorkDoneQueueBoom
}

// failingFailWorkBus is a commandbus.Bus whose Fail always fails with a
// non-ErrLeaseLost error, every other call forwarded to the real bus it
// wraps.
type failingFailWorkBus struct{ commandbus.Bus }

func (failingFailWorkBus) Fail(context.Context, string, string, commandbus.ErrorCode, string) error {
	return errWorkDoneQueueBoom
}

// ClaimKey forwards to the wrapped bus's own KeyClaimer when it has one —
// embedding only promotes commandbus.Bus's own methods, never a backend's
// additional optional interfaces, so a caller needing BOTH a key-scoped
// claim AND this wrapper's failing Fail (trydispatch_test.go's own use)
// needs this forwarded explicitly.
func (b failingFailWorkBus) ClaimKey(ctx context.Context, q commandbus.Queue, key commandbus.Key, claimant string) (commandbus.Task, error) {
	claimer, ok := b.Bus.(commandbus.KeyClaimer)
	if !ok {
		return commandbus.Task{}, errors.New("failingFailWorkBus: wrapped bus has no ClaimKey")
	}
	return claimer.ClaimKey(ctx, q, key, claimant)
}

// failingPeekWorkBus is a commandbus.Bus whose Peek always fails, every
// other call forwarded to the real bus it wraps.
type failingPeekWorkBus struct{ commandbus.Bus }

func (failingPeekWorkBus) Peek(context.Context, commandbus.Queue, int) ([]commandbus.Task, error) {
	return nil, errWorkDoneQueueBoom
}

// failingGetTaskWorkBus is a commandbus.Bus whose GetTask always fails,
// every other call forwarded to the real bus it wraps.
type failingGetTaskWorkBus struct{ commandbus.Bus }

func (failingGetTaskWorkBus) GetTask(context.Context, string) (commandbus.Task, error) {
	return commandbus.Task{}, errWorkDoneQueueBoom
}

// claimedInflightServer builds a Server over a real memory bus with one
// input already submitted and claimed for conv-1, its Inflight entry
// carrying the claim's own TaskUID/LeaseToken the way tryDispatch's own
// write does (claimNextRun in workreport_coordinate_test.go is the same
// recipe) — the shape handleWorkDone's settleClaim/holdClaimForRedelivery/
// recordInputsFromTask all need a real claim to exercise at all.
func claimedInflightServer(t *testing.T) (*Server, commandbus.Bus, commandbus.Task) {
	t.Helper()
	bus := memory.Open()
	item := state.InputItem{ID: "i1", Type: state.InputTask, Payload: "do it"}
	if _, err := convinput.Submit(context.Background(), bus, "conv-1", "i1", item); err != nil {
		t.Fatalf("submit: %v", err)
	}
	claimer, ok := bus.(commandbus.KeyClaimer)
	if !ok {
		t.Fatalf("bus %T has no ClaimKey", bus)
	}
	task, err := claimer.ClaimKey(context.Background(), convinput.Queue, commandbus.Key("conv-1"), "test")
	if err != nil {
		t.Fatalf("claim: %v", err)
	}

	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "conv-1", "agent-ops"
	conv.Status.Inflight = &agentopsv1alpha1.InflightRun{
		RunID: "r1", DispatchedAt: metav1.Now(), TaskUID: task.UID, LeaseToken: task.Lease.Token,
	}
	objs := []client.Object{conv}
	assignUIDs(objs)
	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).
		WithObjects(objs...).WithStatusSubresource(conv).Build()
	s := &Server{
		Reader: c, Client: c, Conversations: testConversations(t, c, "agent-ops"), Runs: testRuns(t, c, "agent-ops"),
		Namespaces: namespace.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}, Activity: activity.New(64),
		Bus: bus,
	}
	return s, bus, task
}

// TestHandleWorkDonePropagatesASettleFailure covers settleClaim's own
// error-wrap (server.go's settle-claim branch) and, through it,
// handleWorkDone's own 500 on a non-nil settleErr: a genuine bus failure
// settling a completed, successful run's claim must surface as an error
// rather than be swallowed the way a benign ErrLeaseLost duplicate is.
func TestHandleWorkDonePropagatesASettleFailure(t *testing.T) {
	s, bus, _ := claimedInflightServer(t)
	s.Bus = failingSettleWorkBus{bus}

	rec := postWorkDone(t, s, map[string]any{
		"convo": "conv-1", "runId": "r1", "status": "succeeded", "result": "done",
	})
	if rec.Code != 500 {
		t.Fatalf("status = %d, want 500 on a genuine settle failure: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), errWorkDoneQueueBoom.Error()) {
		t.Fatalf("the body must name the settle failure, got %s", rec.Body.String())
	}
}

// TestHandleWorkDonePropagatesAHoldFailure covers holdClaimForRedelivery's
// own error-wrap, and the same 500 path as the settle case above, reached
// instead via the hold branch: a run reporting a lost context while the
// storage breaker is open must hold its claim for redelivery, and a bus
// failure doing THAT must surface too.
func TestHandleWorkDonePropagatesAHoldFailure(t *testing.T) {
	s, bus, _ := claimedInflightServer(t)
	for i := 0; i < storagebreaker.Threshold; i++ {
		s.breaker().Report()
	}
	s.Bus = failingFailWorkBus{bus}

	rec := postWorkDone(t, s, map[string]any{
		"convo": "conv-1", "runId": "r1", "status": "succeeded", "result": "done",
		"continuity": ContinuityUnavailable,
	})
	if rec.Code != 500 {
		t.Fatalf("status = %d, want 500 on a genuine hold failure: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), errWorkDoneQueueBoom.Error()) {
		t.Fatalf("the body must name the hold failure, got %s", rec.Body.String())
	}
}

// TestHandleWorkDonePropagatesAPendingCheckFailure covers handleWorkDone's
// own "check pending inputs" wrap inside its state.Mutate closure: a
// transient failure reading the queue's own head for THIS conversation must
// fail the whole report rather than silently guess a phase.
func TestHandleWorkDonePropagatesAPendingCheckFailure(t *testing.T) {
	s, bus, _ := claimedInflightServer(t)
	s.Bus = failingPeekWorkBus{bus}

	rec := postWorkDone(t, s, map[string]any{
		"convo": "conv-1", "runId": "r1", "status": "succeeded", "result": "done",
	})
	if rec.Code != 500 {
		t.Fatalf("status = %d, want 500 on a genuine pending-check failure: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), errWorkDoneQueueBoom.Error()) {
		t.Fatalf("the body must name the pending-check failure, got %s", rec.Body.String())
	}
}

// TestRecordInputsFromTaskReturnsNilOnAGetTaskFailure covers
// recordInputsFromTask's own GetTask-error branch: a task that cannot be
// read back is skipped (nil questions beside the answer), never turned into
// a 500 — the run's own completion is still worth recording.
func TestRecordInputsFromTaskReturnsNilOnAGetTaskFailure(t *testing.T) {
	s, bus, task := claimedInflightServer(t)
	s.Bus = failingGetTaskWorkBus{bus}

	got := s.recordInputsFromTask(context.Background(), task.UID)
	if got != nil {
		t.Fatalf("recordInputsFromTask = %+v, want nil on a GetTask failure", got)
	}
}

// TestRecordInputsFromTaskReturnsNilOnAnUndecodablePayload covers
// recordInputsFromTask's own Decode-error branch: a claimed task whose
// payload this manager cannot parse (e.g. a stale/foreign writer on the
// queue) must not crash the report, only skip the question.
func TestRecordInputsFromTaskReturnsNilOnAnUndecodablePayload(t *testing.T) {
	bus := memory.Open()
	resp, err := bus.Submit(context.Background(), commandbus.SubmitRequest{
		Queue: convinput.Queue, Key: "conv-1", CommandID: "garbage", Payload: []byte("not json"),
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	claimer, ok := bus.(commandbus.KeyClaimer)
	if !ok {
		t.Fatalf("bus %T has no ClaimKey", bus)
	}
	task, err := claimer.ClaimKey(context.Background(), convinput.Queue, commandbus.Key("conv-1"), "test")
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if task.UID != resp.UID {
		t.Fatalf("claimed %s, want %s", task.UID, resp.UID)
	}

	s := &Server{Bus: bus}
	got := s.recordInputsFromTask(context.Background(), task.UID)
	if got != nil {
		t.Fatalf("recordInputsFromTask = %+v, want nil on an undecodable payload", got)
	}
}

