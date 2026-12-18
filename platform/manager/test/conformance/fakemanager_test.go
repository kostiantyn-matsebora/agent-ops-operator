//go:build conformance

package conformance

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Direct HTTP exercise of FakeManager's work-contract additions (GET /work,
// POST /work/done), the same way a runtime's own Control would call them —
// no built binary involved. These pin the FAKE's own behavior; runtime_test.go
// pins the real runtimes/ollama binary against it.

func fakeManagerGet(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestFakeManagerServesAQueuedWorkUnitOnceThenNothing(t *testing.T) {
	mgr := NewFakeManager(t, "unused")
	mgr.QueueWork(map[string]any{"runId": "r1", "convo": "c1", "promptText": "hi"})

	code, body := fakeManagerGet(t, mgr.URL()+"/work?convo=c1&pod=p1&consumer=p1&wait=0")
	if code != 200 || !strings.Contains(body, `"runId":"r1"`) || !strings.Contains(body, `"convo":"c1"`) {
		t.Fatalf("first poll: %d %s", code, body)
	}

	// The same consumer asking again while its claim is held gets the same
	// unit, with its lease, and makes no second claim.
	code, again := fakeManagerGet(t, mgr.URL()+"/work?convo=c1&pod=p1&consumer=p1&wait=0")
	if code != 200 || !strings.Contains(again, `"runId":"r1"`) || !strings.Contains(again, `"leaseMs":30000`) {
		t.Fatalf("a repeat ask by the holder must return its held unit with leaseMs: %d %s", code, again)
	}
	code, _ = fakeManagerGet(t, mgr.URL()+"/work?convo=c1&pod=p2&consumer=p2&wait=0")
	if code != 204 {
		t.Fatalf("another consumer while the claim is held must get 204, got %d", code)
	}

	reqs := mgr.WorkRequests()
	if len(reqs) != 3 || reqs[0].Convo != "c1" || reqs[0].Pod != "p1" || reqs[0].Consumer != "p1" {
		t.Fatalf("every GET /work must be recorded: %+v", reqs)
	}
}

func TestFakeManagerWorkPollWithoutConvoIsRefused(t *testing.T) {
	mgr := NewFakeManager(t, "unused")
	code, body := fakeManagerGet(t, mgr.URL()+"/work?wait=0")
	if code != 400 || !strings.Contains(body, "missing convo") {
		t.Fatalf("an empty convo must be refused naming it: %d %s", code, body)
	}
}

func TestFakeManagerWorkPollWithoutConsumerIsRefusedNamingTheContract(t *testing.T) {
	mgr := NewFakeManager(t, "unused")
	mgr.QueueWork(map[string]any{"runId": "r1", "convo": "c1"})
	code, body := fakeManagerGet(t, mgr.URL()+"/work?convo=c1&pod=p1&wait=0")
	if code != 400 || !strings.Contains(body, "consumer required; this manager speaks runtime contract 6.0.0 (run API)") {
		t.Fatalf("a poll with no consumer must be refused by name: %d %s", code, body)
	}
	if code, _ := fakeManagerGet(t, mgr.URL()+"/work?convo=c1&pod=p1&consumer=p1&wait=0"); code != 200 {
		t.Fatalf("the refused poll must dispatch nothing: the unit is still queued, got %d", code)
	}
}

func TestFakeManagerWorkPollLongPollsUntilAUnitArrives(t *testing.T) {
	mgr := NewFakeManager(t, "unused")
	start := time.Now()
	done := make(chan struct{})
	var code int
	go func() {
		code, _ = fakeManagerGet(t, mgr.URL()+"/work?convo=c1&consumer=p1&wait=5")
		close(done)
	}()
	time.Sleep(200 * time.Millisecond)
	mgr.QueueWork(map[string]any{"runId": "r2", "convo": "c1"})
	<-done
	if code != 200 {
		t.Fatalf("the long poll must return the unit once queued, got %d", code)
	}
	if time.Since(start) >= 5*time.Second {
		t.Fatalf("the unit must be delivered as soon as it is queued, not after the full wait")
	}
}

func TestFakeManagerWorkDoneRecordsTheCompletion(t *testing.T) {
	mgr := NewFakeManager(t, "unused")
	code, body := postJSON(t, mgr.URL()+"/work/done",
		[]byte(`{"convo":"c1","runId":"r1","status":"succeeded","runtimeContextId":"ctx-1"}`), nil)
	if code != 200 || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("POST /work/done: %d %s", code, body)
	}
	cs := mgr.WorkCompletions()
	if len(cs) != 1 || cs[0].RunID != "r1" || cs[0].Convo != "c1" || cs[0].Raw["status"] != "succeeded" {
		t.Fatalf("the completion must be recorded with its decoded body: %+v", cs)
	}
	if ctxID, _ := mgr.WorkState("c1"); ctxID != "ctx-1" {
		t.Fatalf("a reported runtimeContextId must update the latest-wins state, got %q", ctxID)
	}
}

func TestFakeManagerWorkDoneCanBeRejected(t *testing.T) {
	mgr := NewFakeManager(t, "unused")
	mgr.RejectWorkDone(500)
	code, _ := postJSON(t, mgr.URL()+"/work/done", []byte(`{"convo":"c1","runId":"r1","status":"succeeded"}`), nil)
	if code != 500 {
		t.Fatalf("a rejected /work/done must answer the configured status, got %d", code)
	}
	if len(mgr.WorkCompletions()) != 0 {
		t.Fatalf("a rejected report must not be recorded as a completion")
	}
}

func TestFakeManagerWorkStateLeavesOmittedFieldsUntouched(t *testing.T) {
	mgr := NewFakeManager(t, "unused")
	postJSON(t, mgr.URL()+"/work/done",
		[]byte(`{"convo":"c1","runId":"r1","status":"succeeded","runtimeContextId":"ctx-1","brief":"first brief"}`), nil)
	// A second report for the same conversation that omits both fields must
	// leave the previously recorded ones exactly as they were (API-5).
	postJSON(t, mgr.URL()+"/work/done", []byte(`{"convo":"c1","runId":"r2","status":"failed"}`), nil)
	ctxID, brief := mgr.WorkState("c1")
	if ctxID != "ctx-1" || brief != "first brief" {
		t.Fatalf("omitted fields on a later report must not clear the earlier ones: ctx=%q brief=%q", ctxID, brief)
	}
}

// claimed queues one unit and has consumer p1 claim it.
func claimed(t *testing.T, mgr *FakeManager) {
	t.Helper()
	mgr.QueueWork(map[string]any{"runId": "r1", "convo": "c1"})
	if code, body := fakeManagerGet(t, mgr.URL()+"/work?convo=c1&pod=p1&consumer=p1&wait=0"); code != 200 {
		t.Fatalf("claim: %d %s", code, body)
	}
}

func TestFakeManagerWorkRenewExtendsTheHeldClaimAndRefusesTheRest(t *testing.T) {
	mgr := NewFakeManager(t, "unused")
	mgr.SetWorkLeaseMs(900)
	claimed(t, mgr)
	renew := func(body string) (int, string) { return postJSON(t, mgr.URL()+"/work/renew", []byte(body), nil) }

	if code, body := renew(`{"convo":"c1","runId":"r1","consumer":"p1"}`); code != 200 || !strings.Contains(body, `"leaseMs":900`) {
		t.Fatalf("a renewal by the holder: %d %s", code, body)
	}
	if n := len(mgr.WorkRenewals()); n != 1 {
		t.Fatalf("the renewal must be recorded, got %d", n)
	}
	for _, tc := range []struct {
		name, body, reason string
		code               int
	}{
		{"wrong run", `{"convo":"c1","runId":"other","consumer":"p1"}`, "wrong-run", 409},
		{"wrong consumer", `{"convo":"c1","runId":"r1","consumer":"p2"}`, "wrong-consumer", 409},
		{"unknown conversation", `{"convo":"nope","runId":"r1","consumer":"p1"}`, "", 404},
		{"missing field", `{"convo":"c1","consumer":"p1"}`, "", 400},
	} {
		code, body := renew(tc.body)
		if code != tc.code || (tc.reason != "" && !strings.Contains(body, `"reason":"`+tc.reason+`"`)) {
			t.Fatalf("%s: %d %s, want %d %s", tc.name, code, body, tc.code, tc.reason)
		}
	}
	mgr.LoseClaim("c1")
	if code, body := renew(`{"convo":"c1","runId":"r1","consumer":"p1"}`); code != 409 || !strings.Contains(body, `"reason":"lease-lost"`) {
		t.Fatalf("a renewal after the claim was lost: %d %s", code, body)
	}
	if code, body := fakeManagerGet(t, mgr.URL()+"/work?convo=c1&pod=p1&consumer=p1&wait=0"); code != 200 || !strings.Contains(body, `"runId":"r1-again"`) {
		t.Fatalf("a lost claim's unit must be delivered again: %d %s", code, body)
	}
}

func TestFakeManagerWorkFailedRecordsTheReasonAndDeliversTheUnitAgain(t *testing.T) {
	mgr := NewFakeManager(t, "unused")
	claimed(t, mgr)
	if code, _ := postJSON(t, mgr.URL()+"/work/failed", []byte(`{"convo":"c1","runId":"r1","consumer":"p1","reason":"Not A Word"}`), nil); code != 400 {
		t.Fatalf("a reason that is not a lower-case word must be refused, got %d", code)
	}
	if code, body := postJSON(t, mgr.URL()+"/work/failed", []byte(`{"convo":"c1","runId":"r1","consumer":"p2","reason":"timeout"}`), nil); code != 409 || !strings.Contains(body, "wrong-consumer") {
		t.Fatalf("a failure by another consumer: %d %s", code, body)
	}
	if code, body := postJSON(t, mgr.URL()+"/work/failed", []byte(`{"convo":"c1","runId":"r1","consumer":"p1","reason":"timeout","detail":"ran 2s"}`), nil); code != 200 || body == "" {
		t.Fatalf("a failure by the holder: %d %s", code, body)
	}
	fs := mgr.WorkFailures()
	if len(fs) != 1 || fs[0].Reason != "timeout" || fs[0].Detail != "ran 2s" || fs[0].RunID != "r1" {
		t.Fatalf("the failure must be recorded: %+v", fs)
	}
	if code, body := postJSON(t, mgr.URL()+"/work/failed", []byte(`{"convo":"c1","runId":"r1","consumer":"p1","reason":"timeout"}`), nil); code != 409 || !strings.Contains(body, "lease-lost") {
		t.Fatalf("the claim is gone once failed: %d %s", code, body)
	}
	if code, body := fakeManagerGet(t, mgr.URL()+"/work?convo=c1&pod=p1&consumer=p1&wait=0"); code != 200 || !strings.Contains(body, `"runId":"r1-again"`) {
		t.Fatalf("a failed attempt's unit must be delivered again: %d %s", code, body)
	}
	mgr.ClearWork()
}

func TestFakeManagerWorkDoneReleasesTheClaim(t *testing.T) {
	mgr := NewFakeManager(t, "unused")
	claimed(t, mgr)
	postJSON(t, mgr.URL()+"/work/done", []byte(`{"convo":"c1","runId":"r1","status":"succeeded"}`), nil)
	mgr.QueueWork(map[string]any{"runId": "r2", "convo": "c1"})
	if code, body := fakeManagerGet(t, mgr.URL()+"/work?convo=c1&pod=p1&consumer=p1&wait=0"); code != 200 || !strings.Contains(body, `"runId":"r2"`) {
		t.Fatalf("after /work/done the next unit must be claimable: %d %s", code, body)
	}
}
