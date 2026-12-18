package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/httpapi"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// workReq sends one request to the manager's own mux, as the pod's
// input-consumer does.
func workReq(srv *httpapi.Server, method, path string, body any) *httptest.ResponseRecorder {
	var rd *strings.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	} else {
		rd = strings.NewReader("")
	}
	rec := httptest.NewRecorder()
	srvStartMux(srv).ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), method, path, rd))
	return rec
}

// TestInputConsumerEndpointsAgainstARealAPIServer walks the input-consumer's
// calls on a conversation stored as a real Kubernetes object: the version
// refusal, the claim with its lease, a repeat ask, a renewal on a second
// replica, a failed attempt recorded with its number, and the retry.
func TestInputConsumerEndpointsAgainstARealAPIServer(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-claim")
	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "claim-1", ns
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-claim"}
	if err := k8sClient.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}
	reconcile(t, "claim-1")
	id := convoID(t, "claim-1")
	srv := apiServer()
	submitItem(t, srv, "claim-1", agentopsv1alpha1.InputItem{ID: "i1", Type: agentopsv1alpha1.InputTask, Payload: "do things"})

	if rec := workReq(srv, "GET", "/work?convo="+id+"&wait=0", nil); rec.Code != 400 ||
		!strings.Contains(rec.Body.String(), "contract 6.0.0 (run API)") {
		t.Fatalf("no consumer = %d %s, want 400 naming the contract", rec.Code, rec.Body)
	}

	rec := workReq(srv, "GET", "/work?convo="+id+"&pod=p1&consumer=p1&wait=0", nil)
	if rec.Code != 200 {
		t.Fatalf("claim = %d %s", rec.Code, rec.Body)
	}
	var unit struct {
		RunID   string `json:"runId"`
		LeaseMs int64  `json:"leaseMs"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &unit)
	if unit.RunID == "" || unit.LeaseMs <= 0 {
		t.Fatalf("unit = %s, want a run id and the lease", rec.Body)
	}
	var stored agentopsv1alpha1.Conversation
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "claim-1"}, &stored); err != nil {
		t.Fatal(err)
	}
	if inf := stored.Status.Inflight; inf == nil || inf.Consumer != "p1" {
		t.Fatalf("Inflight = %+v, want the consumer stored on the CRD", inf)
	}

	if again := workReq(srv, "GET", "/work?convo="+id+"&pod=p1&consumer=p1&wait=0", nil); again.Code != 200 ||
		!strings.Contains(again.Body.String(), unit.RunID) {
		t.Fatalf("repeat ask = %d %s, want the same run %s", again.Code, again.Body, unit.RunID)
	}

	ref := map[string]string{"convo": id, "runId": unit.RunID, "consumer": "p1"}
	// A second replica: its own value over the same cluster and bus.
	secondReplica := &httpapi.Server{
		Client: srv.Client, Reader: srv.Reader, Conversations: srv.Conversations, Runs: srv.Runs, Blobs: srv.Blobs,
		Namespaces: srv.Namespaces, Bus: srv.Bus, Router: srv.Router, Activity: srv.Activity,
	}
	if rec := workReq(secondReplica, "POST", "/work/renew", ref); rec.Code != 200 {
		t.Fatalf("renew on a second replica = %d %s", rec.Code, rec.Body)
	}
	if rec := workReq(srv, "POST", "/work/renew", map[string]string{"convo": id, "runId": unit.RunID, "consumer": "p2"}); rec.Code != http.StatusConflict {
		t.Fatalf("renew by another consumer = %d, want 409", rec.Code)
	}

	failed := map[string]string{"convo": id, "runId": unit.RunID, "consumer": "p1", "reason": "timeout"}
	if rec := workReq(srv, "POST", "/work/failed", failed); rec.Code != 200 {
		t.Fatalf("failed = %d %s", rec.Code, rec.Body)
	}
	runs, err := srv.Runs.List(ctx, state.Key("claim-1"))
	if err != nil || len(runs) != 1 || runs[0].Result != "timed out, attempt 1 of 5" {
		t.Fatalf("runs = %+v err=%v, want the attempt recorded with its number", runs, err)
	}
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "claim-1"}, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status.Inflight != nil || stored.Status.Phase != agentopsv1alpha1.ConversationQueued {
		t.Fatalf("status = %+v, want no run inflight and the input waiting to be delivered again", stored.Status)
	}
	stats, _ := srv.Bus.Stats(ctx, "in.conversation", commandbus.KindDefault)
	if stats.Scheduled != 1 {
		t.Fatalf("stats = %+v, want the failed input scheduled for redelivery", stats)
	}
}

// TestALateReportAfterTheLeaseLapsedIsRefusedSoTheInputRunsOnce is the scenario
// the system pack found: the manager link is down for longer than a lease, the
// consumer's renewals fail, the claim lapses and the input is delivered again.
// The first consumer then finishes its run and reports late. That report must
// be refused (409) and recorded as nothing: the redelivered run is the one that
// counts, so the input is run, and recorded, exactly once.
func TestALateReportAfterTheLeaseLapsedIsRefusedSoTheInputRunsOnce(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-late")
	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "late-1", ns
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-late"}
	if err := k8sClient.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}
	reconcile(t, "late-1")
	id := convoID(t, "late-1")
	backing := memory.New()
	srv := apiServer()
	srv.Bus, srv.Router.Bus = backing.Bus(), backing.Bus()
	submitItem(t, srv, "late-1", agentopsv1alpha1.InputItem{ID: "i1", Type: agentopsv1alpha1.InputTask, Payload: "water the plants"})

	claim := func(consumer string) string {
		t.Helper()
		rec := workReq(srv, "GET", "/work?convo="+id+"&pod="+consumer+"&consumer="+consumer+"&wait=0", nil)
		if rec.Code != 200 {
			t.Fatalf("claim by %s = %d %s", consumer, rec.Code, rec.Body)
		}
		var unit struct {
			RunID string `json:"runId"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &unit)
		return unit.RunID
	}
	report := func(runID, consumer string) *httptest.ResponseRecorder {
		return workReq(srv, "POST", "/work/done", map[string]any{
			"convo": id, "runId": runID, "consumer": consumer, "status": "succeeded", "result": "watered",
		})
	}
	recorded := func() int {
		runs, err := srv.Runs.List(ctx, state.Key("late-1"))
		if err != nil {
			t.Fatal(err)
		}
		return len(runs)
	}

	first := claim("pod-a")
	// The link is down: no renewal arrives for more than a lease.
	backing.Advance(backing.LeaseDuration() + time.Second)
	// A run id is stamped to the second, so the redelivery lands in a later one.
	time.Sleep(1100 * time.Millisecond)
	second := claim("pod-b")
	if second == first {
		t.Fatal("the redelivered input must run under a new run id")
	}

	// The link is back and the first consumer reports what it finished.
	if rec := report(first, "pod-a"); rec.Code != http.StatusConflict {
		t.Fatalf("late report = %d %s, want 409", rec.Code, rec.Body)
	}
	if n := recorded(); n != 0 {
		t.Fatalf("the refused report was recorded: %d runs, want none", n)
	}

	if rec := report(second, "pod-b"); rec.Code != 200 {
		t.Fatalf("report of the run that holds the claim = %d %s", rec.Code, rec.Body)
	}
	if rec := report(second, "pod-b"); rec.Code != 200 {
		t.Fatalf("a repeated report = %d %s, want 200 so a retry after a lost answer succeeds", rec.Code, rec.Body)
	}
	if n := recorded(); n != 1 {
		t.Fatalf("runs = %d, want the input run and recorded exactly once", n)
	}
	// And the first consumer is still refused once the second one is done.
	if rec := report(first, "pod-a"); rec.Code != http.StatusConflict {
		t.Fatalf("late report after the redelivered run finished = %d %s, want 409", rec.Code, rec.Body)
	}
	if n := recorded(); n != 1 {
		t.Fatalf("runs = %d after the refused late report, want 1", n)
	}
}
