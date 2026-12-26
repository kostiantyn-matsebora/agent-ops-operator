package integration

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/domain/storagebreaker"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler/dispatch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// A conversation's inputs wait on the durable convoy queue "in.conversation"
// and a runtime pod claims its own conversation's next one through GET /work.
// These tests drive that through a real API server: the claim a pod makes, the
// settle its report makes, the hold an unreachable context makes, and the purge
// a deletion makes.

// queueInput submits one task input to a conversation's queue, as a writer does.
func queueInput(t *testing.T, conv, id, payload string) {
	t.Helper()
	err := testInputs.Submit(context.Background(), conv, id, state.InputItem{
		ID: id, Type: state.InputTask, Payload: payload, ReceivedAt: time.Now(),
		Origin: &state.InputOrigin{Kind: state.OriginChannel, Name: "chan-iq", Sender: "sam"},
	}, nil)
	if err != nil {
		t.Fatalf("queue input %s: %v", id, err)
	}
}

// workUnitOf decodes a 200 answer of GET /work.
func workUnitOf(t *testing.T, rec *httptest.ResponseRecorder) dispatch.WorkUnit {
	t.Helper()
	if rec.Code != 200 {
		t.Fatalf("GET /work = %d %s, want a unit", rec.Code, rec.Body.String())
	}
	var unit dispatch.WorkUnit
	if err := json.Unmarshal(rec.Body.Bytes(), &unit); err != nil {
		t.Fatal(err)
	}
	return unit
}

func TestAnIdlePodIsHandedAnInputAsSoonAsItIsQueued(t *testing.T) {
	mkProfile(t, "prof-iq-idle")
	conv := contextConv(t, "iq-idle", "prof-iq-idle")
	srv := apiServer()

	type answer struct {
		rec *httptest.ResponseRecorder
		at  time.Time
	}
	answered := make(chan answer, 1)
	go func() {
		rec := adapterReq(srv, "GET", "/work?convo="+string(conv.UID)+"&wait=20", nil, "")
		answered <- answer{rec, time.Now()}
	}()
	// The pod is idle and long-polling: nothing is waiting for it.
	time.Sleep(500 * time.Millisecond)
	queuedAt := time.Now()
	queueInput(t, conv.Name, "iq-idle-1", "check the disks")

	select {
	case a := <-answered:
		unit := workUnitOf(t, a.rec)
		if unit.RunID == "" || unit.Convo != string(conv.UID) {
			t.Fatalf("unit = %+v, want a run of this conversation", unit)
		}
		if late := a.at.Sub(queuedAt); late > 2*time.Second {
			t.Fatalf("the idle pod was handed the input %s after it was queued, want within one poll", late)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the idle pod's long poll was never handed the input queued for its conversation")
	}

	got := loadConversation(t, conv.Name)
	if got.Status.Inflight == nil || got.Status.Inflight.TaskUID == "" || got.Status.Inflight.ClaimToken == "" {
		t.Fatalf("the run must record the claim it holds: %+v", got.Status.Inflight)
	}
	if got.Status.Phase != agentopsv1alpha1.ConversationWorking {
		t.Fatalf("phase = %q, want Working", got.Status.Phase)
	}

	// One at a time: with a run in flight, a second input is not handed out.
	queueInput(t, conv.Name, "iq-idle-2", "and the memory")
	if rec := adapterReq(srv, "GET", "/work?convo="+string(conv.UID)+"&wait=0", nil, ""); rec.Code != 204 {
		t.Fatalf("a second claim while one is inflight = %d %s, want nothing", rec.Code, rec.Body.String())
	}
}

func TestARetriedReportSettlesOnceAndRecordsOneRun(t *testing.T) {
	mkProfile(t, "prof-iq-retry")
	conv := contextConv(t, "iq-retry", "prof-iq-retry")
	srv := apiServer()
	queueInput(t, conv.Name, "iq-retry-1", "check the disks")
	unit := workUnitOf(t, adapterReq(srv, "GET", "/work?convo="+string(conv.UID)+"&wait=2", nil, ""))

	report := map[string]any{"convo": string(conv.UID), "runId": unit.RunID, "status": "succeeded", "result": "all fine"}
	for attempt := 1; attempt <= 2; attempt++ {
		if rec := adapterReq(srv, "POST", "/work/done", report, ""); rec.Code != 200 {
			t.Fatalf("report attempt %d = %d %s", attempt, rec.Code, rec.Body.String())
		}
	}

	got := loadConversation(t, conv.Name)
	if len(got.Status.Runs) != 1 || got.Status.Runs[0].RunID != unit.RunID {
		t.Fatalf("a retried report must record one run, got %+v", got.Status.Runs)
	}
	if len(got.Status.Runs[0].Inputs) != 1 || got.Status.Runs[0].Inputs[0].Text != "check the disks" {
		t.Fatalf("the run must record the input it consumed, got %+v", got.Status.Runs[0].Inputs)
	}
	if got.Status.Inflight != nil || got.Status.Phase != agentopsv1alpha1.ConversationIdle {
		t.Fatalf("the settled run leaves nothing inflight and the conversation Idle: %+v %q", got.Status.Inflight, got.Status.Phase)
	}
	if waiting, err := testInputs.Waiting(context.Background(), conv.Name); err != nil || len(waiting) != 0 {
		t.Fatalf("the settled input must leave the queue: %v, %v", waiting, err)
	}
	if rec := adapterReq(srv, "GET", "/work?convo="+string(conv.UID)+"&wait=0", nil, ""); rec.Code != 204 {
		t.Fatalf("a settled input must not be handed out again: %d %s", rec.Code, rec.Body.String())
	}
}

// An outage holds an input; it never consumes one. The input stays on the queue
// while contexts are unreachable and is run, with its context, once they answer.
func TestAnInputIsHeldThroughAContextOutageAndRunsAfter(t *testing.T) {
	mkProfile(t, "prof-iq-outage")
	conv := contextConv(t, "iq-outage", "prof-iq-outage")
	withContext := loadConversation(t, conv.Name)
	patch := client.MergeFrom(withContext.DeepCopy())
	withContext.Status.RuntimeContextID = "ctx-iq"
	if err := k8sClient.Status().Patch(context.Background(), withContext, patch); err != nil {
		t.Fatal(err)
	}

	srv := apiServer()
	breaker := storagebreaker.New()
	srv.StorageBreaker = breaker
	for i := 0; i < storagebreaker.Threshold; i++ {
		breaker.Report()
	}
	queueInput(t, conv.Name, "iq-outage-1", "answer me")

	// While the outage lasts, nothing is dispatched and nothing is lost.
	if rec := adapterReq(srv, "GET", "/work?convo="+string(conv.UID)+"&wait=0", nil, ""); rec.Code != 204 {
		t.Fatalf("a continuation during an outage must be held, got %d %s", rec.Code, rec.Body.String())
	}
	if n, err := testInputs.Pending(context.Background(), conv.Name); err != nil || n != 1 {
		t.Fatalf("the held input must still be queued: %d, %v", n, err)
	}

	// Contexts answer again: the same input runs, with the context it continues.
	breaker.Continued()
	unit := workUnitOf(t, adapterReq(srv, "GET", "/work?convo="+string(conv.UID)+"&wait=2", nil, ""))
	if unit.RuntimeContextID != "ctx-iq" {
		t.Fatalf("the input must run with its context, got %+v", unit)
	}

	// A run that reports its context unreachable, with the breaker opening on
	// that very report, puts its input back instead of spending it.
	for i := 0; i < storagebreaker.Threshold-1; i++ {
		breaker.Report()
	}
	rec := adapterReq(srv, "POST", "/work/done", map[string]any{
		"convo": string(conv.UID), "runId": unit.RunID, "status": "failed", "result": "no context",
		"continuity": "unavailable", "continuityReason": "store down",
	}, "")
	if rec.Code != 200 {
		t.Fatalf("report: %d %s", rec.Code, rec.Body.String())
	}
	if n, err := testInputs.Pending(context.Background(), conv.Name); err != nil || n != 1 {
		t.Fatalf("an outage must hold the input of the run it ended, not consume it: %d, %v", n, err)
	}
	if got := loadConversation(t, conv.Name); got.Status.Inflight != nil {
		t.Fatalf("the held run is no longer inflight: %+v", got.Status.Inflight)
	}

	breaker.Continued()
	again := workUnitOf(t, adapterReq(srv, "GET", "/work?convo="+string(conv.UID)+"&wait=10", nil, ""))
	if again.RuntimeContextID != "ctx-iq" || !strings.Contains(again.PromptText, "answer me") {
		t.Fatalf("the held input must run again, with its context: %+v", again)
	}
}

func TestADeletedConversationLeavesNeitherItsQueueNorItsBlobs(t *testing.T) {
	mkProfile(t, "prof-iq-delete")
	conv := contextConv(t, "iq-delete", "prof-iq-delete")
	rc := reconciler()
	reconcileWith(t, rc, conv.Name) // adds the close finalizer

	ctx := context.Background()
	blobs := []state.Key{"iq-delete-blob-1", "iq-delete-blob-2"}
	for i, key := range blobs {
		if err := stores.Blobs.Put(ctx, key, state.Blob{ConversationName: conv.Name, Type: state.InputTask, Payload: "body"}); err != nil {
			t.Fatal(err)
		}
		id := "iq-delete-" + string(rune('1'+i))
		if err := testInputs.Submit(ctx, conv.Name, id, state.InputItem{
			ID: id, Type: state.InputTask, PayloadRef: key, ReceivedAt: time.Now(),
		}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := testInputs.Pending(ctx, conv.Name); err != nil || n != 2 {
		t.Fatalf("setup: two waiting inputs, got %d, %v", n, err)
	}

	if err := k8sClient.Delete(ctx, conv); err != nil {
		t.Fatal(err)
	}
	reconcileWith(t, rc, conv.Name)

	if waiting, err := testInputs.Waiting(ctx, conv.Name); err != nil || len(waiting) != 0 {
		t.Fatalf("the deleted conversation's queue must be purged: %v, %v", waiting, err)
	}
	for _, key := range blobs {
		if _, err := stores.Blobs.Get(ctx, key); !isNotFound(err) {
			t.Fatalf("blob %s must be released with its conversation: %v", key, err)
		}
	}
	var gone agentopsv1alpha1.Conversation
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: conv.Name}, &gone); !apierrors.IsNotFound(err) {
		t.Fatalf("the conversation must be gone: %v", err)
	}
}

func isNotFound(err error) bool {
	return err != nil && (apierrors.IsNotFound(err) || state.IgnoreNotFound(err) == nil)
}
