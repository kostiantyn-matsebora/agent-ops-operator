package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namespace"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

const (
	testConvo    = "conv-1"
	testConsumer = "pod-a"
)

// claimFixture is a Server over a bus whose clock the test moves, a
// conversation named conv-1 and one input waiting on its key.
type claimFixture struct {
	s       *Server
	backing *memory.Backing
}

func newClaimFixture(t *testing.T) *claimFixture {
	t.Helper()
	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = testConvo, "agent-ops"
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-1"}
	profile := &agentopsv1alpha1.AgentProfile{}
	profile.Name, profile.Namespace = "prof-1", "agent-ops"
	profile.Spec.Agent = "ha-engineer"
	profile.Spec.MaxTurns = 60
	objs := []client.Object{conv, profile}
	assignUIDs(objs)
	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).
		WithObjects(objs...).WithStatusSubresource(conv).Build()
	backing := memory.New()
	f := &claimFixture{backing: backing, s: replicaOver(t, c, backing.Bus())}
	item := state.InputItem{ID: "i1", Type: state.InputTask, Payload: "check vacuum"}
	if _, err := convinput.Submit(context.Background(), f.s.Bus, testConvo, "i1", item); err != nil {
		t.Fatalf("submit: %v", err)
	}
	return f
}

// replicaOver is a manager replica sharing the cluster and the bus with the
// others built over the same two: a second replica, for the requests that
// must land on any of them.
func replicaOver(t *testing.T, c client.WithWatch, bus commandbus.Bus) *Server {
	t.Helper()
	ns := namespace.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}
	store, runs, blobs := testConversations(t, c, "agent-ops"), testRuns(t, c, "agent-ops"), testBlobs(c, "agent-ops")
	return &Server{
		Reader: c, Client: c, Conversations: store, Runs: runs, Blobs: blobs, Namespaces: ns,
		Activity: activity.New(64), Bus: bus,
		Router: &chat.Router{Client: c, Reader: c, Conversations: store, Runs: runs, Blobs: blobs, Namespaces: ns, Bus: bus},
	}
}

func call(h http.HandlerFunc, method, target, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequestWithContext(context.Background(), method, target, strings.NewReader(body)))
	return rec
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("body %q is not JSON: %v", rec.Body.String(), err)
	}
	return out
}

func workURL(consumer string, wait int) string {
	u := "/work?convo=" + testConvo + "&pod=" + testConsumer + "&wait=" + string(rune('0'+wait))
	if consumer != "" {
		u += "&consumer=" + consumer
	}
	return u
}

// ask claims (or re-asks) for the conversation's input and returns the unit's
// run id.
func (f *claimFixture) ask(t *testing.T, consumer string) string {
	t.Helper()
	rec := call(f.s.handleWork, http.MethodGet, workURL(consumer, 0), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /work = %d %s, want 200", rec.Code, rec.Body)
	}
	return decodeBody(t, rec)["runId"].(string)
}

func (f *claimFixture) body(runID, consumer string) string {
	b, _ := json.Marshal(heldRef{Convo: testConvo, RunID: runID, Consumer: consumer})
	return string(b)
}

func (f *claimFixture) failedBody(runID, consumer, reason string) string {
	b, _ := json.Marshal(failedRequest{heldRef: heldRef{Convo: testConvo, RunID: runID, Consumer: consumer}, Reason: reason, Detail: "ran too long"})
	return string(b)
}

func (f *claimFixture) record(t *testing.T) state.ConversationRecord {
	t.Helper()
	rec, _, err := f.s.Conversations.Get(context.Background(), testConvo)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func (f *claimFixture) task(t *testing.T) commandbus.Task {
	t.Helper()
	tasks, err := f.s.Bus.(commandbus.KeyLister).ListKey(context.Background(), convinput.Queue, testConvo)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("ListKey = %+v err=%v, want the one input", tasks, err)
	}
	return tasks[0]
}

// ---- GET /work -------------------------------------------------------------

func TestWorkRefusesAnAskWithNoConsumerNamingTheContract(t *testing.T) {
	f := newClaimFixture(t)
	rec := call(f.s.handleWork, http.MethodGet, workURL("", 0), "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	want := "consumer required; this manager speaks runtime contract 6.0.0 (run API)"
	if got := decodeBody(t, rec)["error"]; got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
	if task := f.task(t); task.State != commandbus.StateQueued || task.Attempt != 0 {
		t.Fatalf("a refused ask must claim nothing, got %+v", task)
	}
	if f.record(t).Inflight != nil {
		t.Fatal("a refused ask must record no run")
	}
}

func TestWorkRefusesAMissingConvoAndAnOversizedConsumer(t *testing.T) {
	f := newClaimFixture(t)
	if rec := call(f.s.handleWork, http.MethodGet, "/work?consumer=pod-a", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("no convo = %d, want 400", rec.Code)
	}
	long := strings.Repeat("a", maxConsumerLen+1)
	if rec := call(f.s.handleWork, http.MethodGet, workURL(long, 0), ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized consumer = %d, want 400", rec.Code)
	}
}

func TestWorkReturnsTheUnitWithTheBusWideLease(t *testing.T) {
	f := newClaimFixture(t)
	rec := call(f.s.handleWork, http.MethodGet, workURL(testConsumer, 0), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rec.Code, rec.Body)
	}
	body := decodeBody(t, rec)
	if body["leaseMs"] != float64(f.backing.LeaseDuration().Milliseconds()) {
		t.Fatalf("leaseMs = %v, want %d", body["leaseMs"], f.backing.LeaseDuration().Milliseconds())
	}
	if body["runId"] == "" || body["convo"] != testConvo {
		t.Fatalf("the unit's own fields must stay at the top level: %+v", body)
	}
	if inf := f.record(t).Inflight; inf == nil || inf.Consumer != testConsumer || inf.RunID != body["runId"] {
		t.Fatalf("Inflight = %+v, want the consumer recorded", inf)
	}
}

func TestWorkHandsAConsumerItsOwnHeldUnitBackWithNoSecondClaim(t *testing.T) {
	f := newClaimFixture(t)
	first := f.ask(t, testConsumer)
	before := f.task(t)

	again := call(f.s.handleWork, http.MethodGet, workURL(testConsumer, 0), "")
	if again.Code != http.StatusOK {
		t.Fatalf("repeat ask = %d %s", again.Code, again.Body)
	}
	body := decodeBody(t, again)
	if body["runId"] != first || body["leaseMs"] == nil {
		t.Fatalf("repeat ask = %+v, want run %s and the lease", body, first)
	}
	after := f.task(t)
	if after.Attempt != before.Attempt || after.Lease.Token != before.Lease.Token {
		t.Fatalf("a repeat ask made a second claim: before %+v after %+v", before, after)
	}
}

func TestWorkGivesAnotherConsumerNothingWhileTheClaimIsHeld(t *testing.T) {
	f := newClaimFixture(t)
	f.ask(t, testConsumer)
	rec := call(f.s.handleWork, http.MethodGet, workURL("pod-b", 0), "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("another consumer = %d %s, want 204", rec.Code, rec.Body)
	}
	if got := f.record(t).Inflight; got == nil || got.Consumer != testConsumer {
		t.Fatalf("the holder must be undisturbed, got %+v", got)
	}
}

func TestWorkClaimsAnewWhenTheHeldLeaseLapsed(t *testing.T) {
	f := newClaimFixture(t)
	f.ask(t, testConsumer)
	f.backing.Advance(f.backing.LeaseDuration() + time.Second)

	f.ask(t, testConsumer)
	if task := f.task(t); task.Attempt != 2 {
		t.Fatalf("attempt = %d, want a second claim once the first lapsed", task.Attempt)
	}
}

func TestWorkRefusesABusThatCannotReportItsLease(t *testing.T) {
	f := newClaimFixture(t)
	f.s.Bus = struct{ commandbus.Bus }{f.s.Bus}
	if rec := call(f.s.handleWork, http.MethodGet, workURL(testConsumer, 0), ""); rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 before anything is claimed", rec.Code)
	}
}

// ---- POST /work/renew ------------------------------------------------------

func TestRenewExtendsTheHeldLeasePastOneLease(t *testing.T) {
	f := newClaimFixture(t)
	run := f.ask(t, testConsumer)
	step := f.backing.LeaseDuration() * 6 / 10
	for i := 0; i < 3; i++ {
		f.backing.Advance(step)
		rec := call(f.s.handleWorkRenew, http.MethodPost, "/work/renew", f.body(run, testConsumer))
		if rec.Code != http.StatusOK || decodeBody(t, rec)["leaseMs"] != float64(f.backing.LeaseDuration().Milliseconds()) {
			t.Fatalf("renew %d = %d %s", i+1, rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), f.record(t).Inflight.LeaseToken) {
			t.Fatal("the lease token must never be on the wire")
		}
	}
	if task := f.task(t); task.State != commandbus.StateRunning || task.Attempt != 1 {
		t.Fatalf("after 1.8 leases of renewals the input must still be the same claim, got %+v", task)
	}
}

func TestRenewLandsOnAnyReplica(t *testing.T) {
	f := newClaimFixture(t)
	run := f.ask(t, testConsumer)
	other := replicaOver(t, f.s.Client.(client.WithWatch), f.s.Bus)

	rec := call(other.handleWorkRenew, http.MethodPost, "/work/renew", f.body(run, testConsumer))
	if rec.Code != http.StatusOK {
		t.Fatalf("renew on another replica = %d %s", rec.Code, rec.Body)
	}
}

func TestRenewAndFailedAnswerEveryRefusal(t *testing.T) {
	f := newClaimFixture(t)
	run := f.ask(t, testConsumer)
	cases := []struct {
		name   string
		body   string
		status int
		reason string
	}{
		{"not JSON", "{", http.StatusBadRequest, ""},
		{"no convo", `{"runId":"` + run + `","consumer":"pod-a"}`, http.StatusBadRequest, ""},
		{"no run", `{"convo":"conv-1","consumer":"pod-a"}`, http.StatusBadRequest, ""},
		{"no consumer", `{"convo":"conv-1","runId":"` + run + `"}`, http.StatusBadRequest, ""},
		{"unknown conversation", `{"convo":"nope","runId":"x","consumer":"pod-a"}`, http.StatusNotFound, ""},
		{"another run", f.body("not-the-run", testConsumer), http.StatusConflict, reasonWrongRun},
		{"another consumer", f.body(run, "pod-b"), http.StatusConflict, reasonWrongConsumer},
	}
	endpoints := map[string]http.HandlerFunc{"renew": f.s.handleWorkRenew, "failed": f.s.handleWorkFailed}
	for endpoint, h := range endpoints {
		for _, tc := range cases {
			t.Run(endpoint+"/"+tc.name, func(t *testing.T) {
				body := tc.body
				if endpoint == "failed" {
					body = withReason(t, body)
				}
				rec := call(h, http.MethodPost, "/work/"+endpoint, body)
				if rec.Code != tc.status {
					t.Fatalf("status = %d %s, want %d", rec.Code, rec.Body, tc.status)
				}
				if tc.reason != "" && decodeBody(t, rec)["reason"] != tc.reason {
					t.Fatalf("reason = %v, want %s", decodeBody(t, rec)["reason"], tc.reason)
				}
			})
		}
	}
	if f.record(t).Inflight == nil || f.task(t).State != commandbus.StateRunning {
		t.Fatal("a refused request must leave the held claim alone")
	}
}

// withReason adds a valid failure reason to a request body that parses, so a
// failed-endpoint case reaches the check it is about instead of the reason's.
func withReason(t *testing.T, body string) string {
	t.Helper()
	var m map[string]any
	if json.Unmarshal([]byte(body), &m) != nil {
		return body
	}
	m["reason"] = "timeout"
	out, _ := json.Marshal(m)
	return string(out)
}

func TestRenewRefusesAClaimThatIsGone(t *testing.T) {
	f := newClaimFixture(t)
	run := f.ask(t, testConsumer)

	t.Run("lease lapsed", func(t *testing.T) {
		f.backing.Advance(f.backing.LeaseDuration() + time.Second)
		rec := call(f.s.handleWorkRenew, http.MethodPost, "/work/renew", f.body(run, testConsumer))
		if rec.Code != http.StatusConflict || decodeBody(t, rec)["reason"] != reasonLeaseLost {
			t.Fatalf("renew after the lapse = %d %s, want 409 lease-lost", rec.Code, rec.Body)
		}
	})
	t.Run("nothing inflight", func(t *testing.T) {
		if _, err := state.Mutate(context.Background(), f.s.Conversations, testConvo, func(c *state.ConversationRecord) error {
			c.Inflight = nil
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		rec := call(f.s.handleWorkRenew, http.MethodPost, "/work/renew", f.body(run, testConsumer))
		if rec.Code != http.StatusConflict || decodeBody(t, rec)["reason"] != reasonLeaseLost {
			t.Fatalf("renew with no run held = %d %s, want 409 lease-lost", rec.Code, rec.Body)
		}
	})
}

func TestRenewNeedsABusThatCanRenew(t *testing.T) {
	f := newClaimFixture(t)
	run := f.ask(t, testConsumer)
	f.s.Bus = noRenewBus{f.s.Bus.(leasedBus)}
	rec := call(f.s.handleWorkRenew, http.MethodPost, "/work/renew", f.body(run, testConsumer))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

// leasedBus is a bus that reports its lease.
type leasedBus interface {
	commandbus.Bus
	commandbus.LeaseReporter
}

// noRenewBus is a bus that reports a lease and renews nothing.
type noRenewBus struct{ leasedBus }

// ---- POST /work/failed -----------------------------------------------------

func TestFailedRecordsTheAttemptFreesTheRunAndRetriesTheInput(t *testing.T) {
	f := newClaimFixture(t)
	run := f.ask(t, testConsumer)
	token := f.record(t).Inflight.LeaseToken

	rec := call(f.s.handleWorkFailed, http.MethodPost, "/work/failed", f.failedBody(run, testConsumer, "timeout"))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "{}" {
		t.Fatalf("status = %d %q, want 200 {}", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), token) {
		t.Fatal("the lease token must never be on the wire")
	}
	got := f.record(t)
	if got.Inflight != nil || got.Phase != state.PhaseQueued {
		t.Fatalf("record = inflight %+v phase %q, want the run cleared and the input Queued for redelivery", got.Inflight, got.Phase)
	}
	runs, _ := f.s.Runs.List(context.Background(), testConvo)
	if len(runs) != 1 || runs[0].Status != "failed" || runs[0].Result != "timed out, attempt 1 of 5" {
		t.Fatalf("runs = %+v, want the failed attempt with its number", runs)
	}
	if task := f.task(t); task.State != commandbus.StateRetrying || !strings.Contains(task.Detail, "ran too long") {
		t.Fatalf("task = %+v, want Retrying", task)
	}

	again := call(f.s.handleWorkFailed, http.MethodPost, "/work/failed", f.failedBody(run, testConsumer, "timeout"))
	if again.Code != http.StatusConflict {
		t.Fatalf("a repeated failure report = %d, want 409 (the claim is gone)", again.Code)
	}
}

func TestFailedAfterTheLastAttemptRecordsAFinalRunAndKeepsTheConversationOpen(t *testing.T) {
	f := newClaimFixture(t)
	for attempt := 1; attempt <= 5; attempt++ {
		run := f.ask(t, testConsumer)
		rec := call(f.s.handleWorkFailed, http.MethodPost, "/work/failed", f.failedBody(run, testConsumer, "timeout"))
		if rec.Code != http.StatusOK {
			t.Fatalf("attempt %d: %d %s", attempt, rec.Code, rec.Body)
		}
		f.backing.Advance(time.Minute)
	}
	got := f.record(t)
	if got.Phase == state.PhaseClosed || got.Inflight != nil {
		t.Fatalf("the conversation must stay open and free, got phase %q inflight %+v", got.Phase, got.Inflight)
	}
	if got.Phase != state.PhaseIdle {
		t.Fatalf("phase = %q, want Idle: nothing is left to run", got.Phase)
	}
	runs, _ := f.s.Runs.List(context.Background(), testConvo)
	if len(runs) != 6 || !strings.Contains(runs[5].Result, "not run") {
		t.Fatalf("runs = %+v, want five attempts and a final run", runs)
	}
	if dead, _ := f.s.Bus.DeadLetters(context.Background(), convinput.Queue); len(dead) != 1 {
		t.Fatalf("dead letters = %d, want the input dead-lettered loudly", len(dead))
	}
}

func TestFailedRejectsAReasonThatIsNotAWord(t *testing.T) {
	f := newClaimFixture(t)
	run := f.ask(t, testConsumer)
	for _, reason := range []string{"", "Timeout", "two words", strings.Repeat("a", 64), "a/b"} {
		rec := call(f.s.handleWorkFailed, http.MethodPost, "/work/failed", f.failedBody(run, testConsumer, reason))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("reason %q = %d, want 400", reason, rec.Code)
		}
	}
	if f.record(t).Inflight == nil {
		t.Fatal("a refused report must leave the run held")
	}
}

func TestFailedRefusesALapsedClaim(t *testing.T) {
	f := newClaimFixture(t)
	run := f.ask(t, testConsumer)
	f.backing.Advance(f.backing.LeaseDuration() + time.Second)
	rec := call(f.s.handleWorkFailed, http.MethodPost, "/work/failed", f.failedBody(run, testConsumer, "timeout"))
	if rec.Code != http.StatusConflict || decodeBody(t, rec)["reason"] != reasonLeaseLost {
		t.Fatalf("status = %d %s, want 409 lease-lost", rec.Code, rec.Body)
	}
	if runs, _ := f.s.Runs.List(context.Background(), testConvo); len(runs) != 0 {
		t.Fatalf("a claim that is not held records no run, got %+v", runs)
	}
}

func TestFailedWithNoRouterFailsFast(t *testing.T) {
	f := newClaimFixture(t)
	run := f.ask(t, testConsumer)
	f.s.Router = nil
	if rec := call(f.s.handleWorkFailed, http.MethodPost, "/work/failed", f.failedBody(run, testConsumer, "timeout")); rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestFailedLeavesAClosedConversationClosed(t *testing.T) {
	f := newClaimFixture(t)
	run := f.ask(t, testConsumer)
	if _, err := state.Mutate(context.Background(), f.s.Conversations, testConvo, func(c *state.ConversationRecord) error {
		c.Phase = state.PhaseClosed
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if rec := call(f.s.handleWorkFailed, http.MethodPost, "/work/failed", f.failedBody(run, testConsumer, "cancelled")); rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rec.Code, rec.Body)
	}
	if got := f.record(t).Phase; got != state.PhaseClosed {
		t.Fatalf("phase = %q, want Closed to stay Closed", got)
	}
}

func TestTruncateDetailCutsOnACharacterBoundary(t *testing.T) {
	if got := truncateDetail("short"); got != "short" {
		t.Fatalf("got %q", got)
	}
	long := strings.Repeat("é", maxFailureDetail) // 2 bytes each
	got := truncateDetail(long)
	if len(got) > maxFailureDetail || strings.ToValidUTF8(got, "") != got {
		t.Fatalf("len %d, valid UTF-8 %v", len(got), strings.ToValidUTF8(got, "") == got)
	}
}

// ---- POST /work/done --------------------------------------------------------

// doneBody is an input-consumer's report: the consumer is named.
func (f *claimFixture) doneBody(runID, consumer string) string {
	b, _ := json.Marshal(map[string]any{
		"convo": testConvo, "runId": runID, "consumer": consumer, "status": "succeeded", "result": "ok",
	})
	return string(b)
}

func (f *claimFixture) done(runID, consumer string) *httptest.ResponseRecorder {
	return call(f.s.handleWorkDone, http.MethodPost, "/work/done", f.doneBody(runID, consumer))
}

func (f *claimFixture) runCount(t *testing.T) int {
	t.Helper()
	runs, err := f.s.Runs.List(context.Background(), testConvo)
	if err != nil {
		t.Fatal(err)
	}
	return len(runs)
}

func TestDoneOfAHeldClaimSettlesItAndAnIdenticalRepeatStillAnswers200(t *testing.T) {
	f := newClaimFixture(t)
	run := f.ask(t, testConsumer)
	if rec := f.done(run, testConsumer); rec.Code != 200 {
		t.Fatalf("done of a held claim = %d %s, want 200", rec.Code, rec.Body)
	}
	if rec := f.done(run, testConsumer); rec.Code != 200 {
		t.Fatalf("a repeated done = %d %s, want 200 so the consumer's retry succeeds", rec.Code, rec.Body)
	}
	if n := f.runCount(t); n != 1 {
		t.Fatalf("runs = %d, want the run recorded once", n)
	}
}

func TestDoneAfterTheLeaseLapsedIsRefusedAndRecordsNothing(t *testing.T) {
	f := newClaimFixture(t)
	run := f.ask(t, testConsumer)
	f.backing.Advance(f.backing.LeaseDuration() + time.Second)

	rec := f.done(run, testConsumer)
	if rec.Code != http.StatusConflict || decodeBody(t, rec)["reason"] != reasonLeaseLost {
		t.Fatalf("late done = %d %s, want 409 lease-lost", rec.Code, rec.Body)
	}
	if n := f.runCount(t); n != 0 {
		t.Fatalf("a refused report recorded %d runs, want none", n)
	}
	if f.record(t).Inflight == nil {
		t.Fatal("a refused report must leave the claim's record alone")
	}
}

func TestDoneAfterTheInputWasRedeliveredToAnotherRunIsRefused(t *testing.T) {
	f := newClaimFixture(t)
	first := f.ask(t, testConsumer)
	f.backing.Advance(f.backing.LeaseDuration() + time.Second)
	// A run id is stamped to the second (dispatch.go), so the redelivery waits
	// out the second the first one was dispatched in.
	time.Sleep(1100 * time.Millisecond)
	second := f.ask(t, "pod-b")
	if first == second {
		t.Fatal("the redelivered input must run under a new run id")
	}

	rec := f.done(first, testConsumer)
	if rec.Code != http.StatusConflict || decodeBody(t, rec)["reason"] != reasonWrongRun {
		t.Fatalf("done of the superseded run = %d %s, want 409 wrong-run", rec.Code, rec.Body)
	}
	if n := f.runCount(t); n != 0 {
		t.Fatalf("a refused report recorded %d runs, want none", n)
	}
	if rec := f.done(second, "pod-b"); rec.Code != 200 {
		t.Fatalf("done of the run that holds the claim = %d %s, want 200", rec.Code, rec.Body)
	}
}

func TestDoneRefusesAnotherConsumerAndAConversationHoldingNothing(t *testing.T) {
	f := newClaimFixture(t)
	run := f.ask(t, testConsumer)
	rec := f.done(run, "pod-b")
	if rec.Code != http.StatusConflict || decodeBody(t, rec)["reason"] != reasonWrongConsumer {
		t.Fatalf("done by another consumer = %d %s, want 409 wrong-consumer", rec.Code, rec.Body)
	}
	if _, err := state.Mutate(context.Background(), f.s.Conversations, testConvo, func(c *state.ConversationRecord) error {
		c.Inflight = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rec = f.done(run, testConsumer)
	if rec.Code != http.StatusConflict || decodeBody(t, rec)["reason"] != reasonLeaseLost {
		t.Fatalf("done with no run held = %d %s, want 409 lease-lost", rec.Code, rec.Body)
	}
}
