// Tests for the five routes channel-output-only retires (design D-f): each
// answers 410 naming its replacement for one manager release, 401 still
// wins when the caller presents no valid credential, and the notice ends
// (404) once RetiredRoutesGraceOver is set. These used to be end-to-end
// accept tests (async-command-bus design D-9) for the routes' own business
// logic — ported to /command/* (command_test.go) and the reply-signal lane
// (replysignal_test.go) along with that logic; what is left here is the
// retirement behaviour itself, plus the one pure-Router test
// (TestReopenConversationRefusesARecordMarkedForDeletionBetweenAcceptAndRun)
// that never depended on either route.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// markDeleting gives conv a finalizer and a DeletionTimestamp, the shape a
// record held by a finalizer carries (design conversation-identity,
// Decision 5): present in the store, but not a LIVE match. The fake client
// honours a pre-seeded finalizer the same way the apiserver does — a bare
// DeletionTimestamp with no finalizer would be removed outright, so the
// finalizer is what keeps it readable at all.
func markDeleting(conv *agentopsv1alpha1.Conversation) *agentopsv1alpha1.Conversation {
	conv.Finalizers = []string{"test/hold"}
	now := metav1.Now()
	conv.DeletionTimestamp = &now
	return conv
}

// acceptReq issues a request against s.Handler() with the master adapter
// token — still the credential every retired route's adapterAuth wrapper
// accepts.
func acceptReq(s *Server, method, path string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Authorization", "Bearer "+s.AdapterToken)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

// drainAllConvTasks claims and handles every task currently queued or
// retry-eligible on ConversationQueue, in a bounded number of rounds — the "run the
// registered consumer pool" half of this package's test guidance, for a
// handler test that only cares about the eventual effect, not the code
// classification (statetasks_test.go/convtasks_test.go cover that).
func drainAllConvTasks(t *testing.T, s *Server, bus command.Transport, taskIDs []string) {
	t.Helper()
	for range taskIDs {
		drainOneConvTask(t, s, bus)
	}
}

func acceptedIDs(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	var out struct {
		TaskIDs []string `json:"taskIds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.TaskIDs
}

// taskReopen's own re-check (Router.ReopenConversation), for the race accept
// alone cannot close: the record was live when /reopen was accepted, and
// gained its deletion marker before the task actually ran. Never depended
// on the retired /channel/* route — it calls the Router method directly —
// so it survives the route's retirement unchanged.
func TestReopenConversationRefusesARecordMarkedForDeletionBetweenAcceptAndRun(t *testing.T) {
	conv := markDeleting(convTestBoundConv("conv-1", "c1", "t1"))
	conv.Status.Phase = agentopsv1alpha1.ConversationClosed
	s, _, _ := busServer(t, convTestChannel("c1", "slack"), conv)
	rec, _, err := s.Conversations.Get(context.Background(), state.Key("conv-1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Router.ReopenConversation(context.Background(), &rec); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("want state.ErrNotFound, got %v", err)
	}
}

// retiredRouteCases is the design D-f replacement table (spec.md's own),
// one row per retired route, shared by every 4.1 test below.
var retiredRouteCases = []struct {
	name            string
	path            string
	wantError       string
	wantReplacement string
}{
	{
		name:            "channel inbound",
		path:            "/channel/inbound",
		wantError:       "retired in channel contract 4.0.0: a reply is a chat signal",
		wantReplacement: "POST /signal/inbound with kind chat",
	},
	{
		name:            "conversation reopen",
		path:            "/channel/conversations/conv-1/reopen",
		wantError:       "retired in channel contract 4.0.0: reopening a conversation is a command",
		wantReplacement: "POST /command/conversations/{name}/reopen",
	},
	{
		name:            "conversation delete",
		path:            "/channel/conversations/conv-1/delete",
		wantError:       "retired in channel contract 4.0.0: deleting a conversation is a command",
		wantReplacement: "POST /command/conversations/{name}/delete",
	},
	{
		name:            "conversation reset-context",
		path:            "/channel/conversations/conv-1/reset-context",
		wantError:       "retired in channel contract 4.0.0: resetting context is a command",
		wantReplacement: "POST /command/conversations/{name}/reset-context",
	},
	{
		name:            "channel read",
		path:            "/channel/read",
		wantError:       "retired in channel contract 4.0.0: marking a thread read is a command",
		wantReplacement: "POST /command/conversations/read",
	},
}

// A retired route says where to go (spec.md scenario): an authenticated
// caller posting to any of the five routes, during the release that serves
// the notice, gets 410 with error/replacement naming the exact successor —
// and nothing is routed, which an empty/garbage body proves (the handler
// never reads it).
func TestRetiredRouteAnswers410NamingItsReplacement(t *testing.T) {
	for _, tc := range retiredRouteCases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := busServer(t)
			rec := acceptReq(s, "POST", tc.path, map[string]any{"anything": "at all"})
			if rec.Code != 410 {
				t.Fatalf("want 410, got %d: %s", rec.Code, rec.Body.String())
			}
			var got retiredReply
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Error != tc.wantError {
				t.Fatalf("error = %q, want %q", got.Error, tc.wantError)
			}
			if got.Replacement != tc.wantReplacement {
				t.Fatalf("replacement = %q, want %q", got.Replacement, tc.wantReplacement)
			}
		})
	}
}

// An unauthenticated caller learns nothing (spec.md scenario): 401 wins
// over 410 — adapterAuth refuses before retiredChannelRoute ever runs, so
// the notice itself (which route, which replacement) never reaches a
// caller with no valid credential.
func TestRetiredRouteUnauthenticatedCallerGets401(t *testing.T) {
	for _, tc := range retiredRouteCases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := busServer(t)
			req := httptest.NewRequestWithContext(context.Background(), "POST", tc.path, bytes.NewReader(nil))
			// No Authorization header at all — the "no valid token" case the
			// spec requires still answering 401, not the retirement notice.
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, req)
			if rec.Code != 401 {
				t.Fatalf("an unauthenticated caller must get 401 before learning the route is retired, got %d: %s",
					rec.Code, rec.Body.String())
			}
		})
	}
}

// A wrong credential (one that simply fails to derive) gets the same 401,
// not the 410 — the notice reveals nothing to a caller presenting the
// wrong bearer token either, not only to one presenting none.
func TestRetiredRouteWrongCredentialGets401(t *testing.T) {
	s, _, _ := busServer(t)
	req := httptest.NewRequestWithContext(context.Background(), "POST", "/channel/inbound", bytes.NewReader(nil))
	req.Header.Set("Authorization", "Bearer not-the-adapter-token")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("want 401 for a wrong credential, got %d: %s", rec.Code, rec.Body.String())
	}
}

// The notice ends (spec.md scenario): past RetiredRoutesGraceOver the five
// routes answer 404 exactly as any route this mux never registered would —
// never the 410 body, which would otherwise outlive the one release it was
// promised for.
func TestRetiredRouteAnswers404OncePastTheGrace(t *testing.T) {
	for _, tc := range retiredRouteCases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := busServer(t)
			s.RetiredRoutesGraceOver = true
			rec := acceptReq(s, "POST", tc.path, map[string]any{})
			if rec.Code != 404 {
				t.Fatalf("want 404 once the grace release has passed, got %d: %s", rec.Code, rec.Body.String())
			}
		})
	}
}
