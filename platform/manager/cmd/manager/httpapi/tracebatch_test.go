package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	conversationstrigger "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/trigger"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/tracehub"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// traceTestWaitDeadline bounds every "did the hub deliver/not deliver"
// wait below — a condition with a deadline, never a bare time.Sleep (go.md).
const traceTestWaitDeadline = time.Second

// traceServer builds a Server holding one conversation, conv-a, whose
// current inflight run is r1 — the same shape workReportServer uses for
// /work/done, with its own *tracehub.Hub wired so a test can observe what
// PostTrace forwards.
func traceServer(t *testing.T, inflightRunID string) *Server {
	t.Helper()
	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "conv-a", "agent-ops"
	if inflightRunID != "" {
		conv.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: inflightRunID, DispatchedAt: metav1.Now()}
	}
	objs := []client.Object{conv}
	assignUIDs(objs)
	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).
		WithObjects(objs...).WithStatusSubresource(conv).Build()
	s := &Server{
		Reader: c, Client: c, Conversations: testConversations(t, c, "agent-ops"),
		Runs: testRuns(t, c, "agent-ops"), Blobs: testBlobs(c, "agent-ops"),
		Namespaces: kernel.Namespaces{Control: "agent-ops", Conversations: "agent-ops"},
		Trace:      tracehub.New(),
	}
	attachPeers(t, s, nil)
	return s
}

func postWorkTrace(s *Server, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.ensureCommands()
	httptransport.Sync(s.Commands, conversationstrigger.DecodeTraceBatch, conversationstrigger.EncodeTraceBatch)(
		rec, httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/work/trace", strings.NewReader(body)))
	return rec
}

// subscribeAll opens a subscription that admits every conversation — the
// shape a stateAccess adapter's reach reduces to.
func subscribeAll(ctx context.Context, h *tracehub.Hub) <-chan tracehub.Event {
	return h.Subscribe(ctx, func(context.Context, string) bool { return true })
}

func TestPostWorkTraceRefusesAMissingRequiredField(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, body, wantField string
	}{
		{"convo", `{"events":[{"runId":"r1","seq":1,"kind":"text"}]}`, "convo"},
		{"runId", `{"events":[{"convo":"conv-a","seq":1,"kind":"text"}]}`, "runId"},
		{"seq", `{"events":[{"convo":"conv-a","runId":"r1","kind":"text"}]}`, "seq"},
		{"kind", `{"events":[{"convo":"conv-a","runId":"r1","seq":1}]}`, "kind"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := traceServer(t, "r1")
			rec := postWorkTrace(s, tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			var out map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if !strings.Contains(out["error"], tc.wantField) {
				t.Fatalf("error = %q, want it to name %q", out["error"], tc.wantField)
			}
		})
	}
}

func TestPostWorkTraceRefusesAnOversizedField(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, field string
		over        int
	}{
		{"arguments", "arguments", 8<<10 + 1},
		{"output", "output", 32<<10 + 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := traceServer(t, "r1")
			body, _ := json.Marshal(map[string]any{"events": []map[string]any{{
				"convo": "conv-a", "runId": "r1", "seq": 1, "kind": "tool.start",
				tc.field: strings.Repeat("a", tc.over),
			}}})
			rec := postWorkTrace(s, string(body))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			var out map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if !strings.Contains(out["error"], tc.field) {
				t.Fatalf("error = %q, want it to name %q", out["error"], tc.field)
			}
		})
	}
}

func TestPostWorkTraceRefuses404ForAnUnknownConversation(t *testing.T) {
	t.Parallel()
	s := traceServer(t, "r1")
	rec := postWorkTrace(s, `{"events":[{"convo":"no-such-convo","runId":"r1","seq":1,"kind":"text"}]}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

// A batch for a run that is no longer (or never was) the conversation's
// inflight run is accepted and discarded (API-15, design D6): 200, and
// nothing reaches a subscriber.
func TestPostWorkTraceDiscardsSilentlyForANonInflightRun(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, inflight, posted string
	}{
		{"no inflight run at all", "", "r1"},
		{"a different run id", "r1", "r2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := traceServer(t, tc.inflight)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sub := subscribeAll(ctx, s.Trace)

			body, _ := json.Marshal(map[string]any{"events": []map[string]any{{
				"convo": "conv-a", "runId": tc.posted, "seq": 1, "kind": "text", "text": "hi",
			}}})
			rec := postWorkTrace(s, string(body))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			var out map[string]bool
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || !out["ok"] {
				t.Fatalf(`body = %s, want {"ok":true}`, rec.Body.String())
			}
			select {
			case ev := <-sub:
				t.Fatalf("a non-inflight run's event must never reach a subscriber, got %s", ev.Data)
			case <-time.After(50 * time.Millisecond):
			}
		})
	}
}

// An accepted batch for the current inflight run is forwarded to every
// subscriber, byte for byte.
func TestPostWorkTraceForwardsAnAcceptedBatchToTheHub(t *testing.T) {
	t.Parallel()
	s := traceServer(t, "r1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub := subscribeAll(ctx, s.Trace)

	body, _ := json.Marshal(map[string]any{"events": []map[string]any{{
		"convo": "conv-a", "runId": "r1", "seq": 1, "kind": "text", "text": "hi",
	}}})
	rec := postWorkTrace(s, string(body))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	select {
	case ev := <-sub:
		var got map[string]any
		if err := json.Unmarshal(ev.Data, &got); err != nil {
			t.Fatalf("decode forwarded event: %v", err)
		}
		if got["text"] != "hi" || got["convo"] != "conv-a" {
			t.Fatalf("forwarded event = %v", got)
		}
	case <-time.After(traceTestWaitDeadline):
		t.Fatal("accepted event never reached the subscriber")
	}
}
