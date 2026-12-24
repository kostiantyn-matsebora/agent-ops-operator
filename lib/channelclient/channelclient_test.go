package channelclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newFakeManager starts a fake manager serving the /channel/* routes this
// client speaks, and returns a client pointed at it plus the mux so a test can
// add its own handlers.
func newFakeManager(t *testing.T) (*Manager, *http.ServeMux) {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	m := NewManager(srv.URL, "test-token")
	return m, mux
}

// NewManager builds a usable client: the base URL and token it was given, and
// a timeout that leaves room for the 25s ops long-poll.
func TestNewManagerBuildsAUsableClient(t *testing.T) {
	m := NewManager("http://example.invalid", "secret-token")
	if m.BaseURL != "http://example.invalid" {
		t.Fatalf("BaseURL = %q", m.BaseURL)
	}
	if m.Token != "secret-token" {
		t.Fatalf("Token = %q", m.Token)
	}
	if m.HTTP == nil || m.HTTP.Timeout != 40*time.Second {
		t.Fatalf("HTTP client not configured with the 40s timeout: %+v", m.HTTP)
	}
}

// SetDeliveryTTL records the TTL so RetryBudget can pace off it — already
// exercised indirectly by retrybudget_test.go, but the setter itself needs its
// own line of coverage.
func TestSetDeliveryTTLIsReadBackByRetryBudget(t *testing.T) {
	op := &Op{}
	op.SetDeliveryTTL(5 * time.Minute)
	want := 5*time.Minute - maxReportMargin
	if got := op.RetryBudget(); got != want {
		t.Fatalf("RetryBudget() = %v, want %v", got, want)
	}
}

// NextOp delivers the op the manager answers with, and reports the vocabulary
// revision header on a 200 the same as it would on a 204 (MGR-4, channel-adapter.md).
func TestNextOpDeliversTheOfferedOperation(t *testing.T) {
	m, mux := newFakeManager(t)
	mux.HandleFunc("/channel/ops", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("adapter"); got != "telegram" {
			t.Errorf("adapter query param = %q, want telegram", got)
		}
		if got := r.URL.Query().Get("contract"); got != ContractVersion {
			t.Errorf("contract query param = %q, want %q", got, ContractVersion)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization header = %q", got)
		}
		w.Header().Set(VocabularyRevisionHeader, "rev-7")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Op{ID: "send:conv-1:tg-ops:run-1", Channel: "telegram", Kind: "send"})
	})

	op, rev, err := m.NextOp(context.Background(), "telegram", 5)
	if err != nil {
		t.Fatalf("NextOp: %v", err)
	}
	if op == nil || op.ID != "send:conv-1:tg-ops:run-1" {
		t.Fatalf("op = %+v", op)
	}
	if rev != "rev-7" {
		t.Fatalf("revision = %q, want rev-7", rev)
	}
}

// A 204 means nothing arrived in time: no op, no error, but the revision still
// rides the response (channel-adapter.md: "The 200 that delivers an op and the
// 204 that delivers none" both carry the header).
func TestNextOpOnNoContentReportsNoOpButStillTheRevision(t *testing.T) {
	m, mux := newFakeManager(t)
	mux.HandleFunc("/channel/ops", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(VocabularyRevisionHeader, "rev-9")
		w.WriteHeader(http.StatusNoContent)
	})

	op, rev, err := m.NextOp(context.Background(), "telegram", 5)
	if err != nil {
		t.Fatalf("NextOp: %v", err)
	}
	if op != nil {
		t.Fatalf("op = %+v, want nil", op)
	}
	if rev != "rev-9" {
		t.Fatalf("revision = %q, want rev-9", rev)
	}
}

// A 503 means a non-leader replica answered, not a failure: NextOp must report
// no op and no error, and must not surface the status as a refusal (durable-chat-ops-broker).
func TestNextOpOnServiceUnavailableIsNotAnError(t *testing.T) {
	m, mux := newFakeManager(t)
	mux.HandleFunc("/channel/ops", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})

	op, _, err := m.NextOp(context.Background(), "telegram", 5)
	if err != nil {
		t.Fatalf("NextOp: %v, want no error on a non-leader 503", err)
	}
	if op != nil {
		t.Fatalf("op = %+v, want nil", op)
	}
}

// A genuine failure (400, refused by the manager) must surface as an error —
// this is the "an HTTP error becomes a typed refusal" mapping, through
// baseclient.StatusError on IsRefused.
func TestNextOpOnARefusedRequestReturnsAnError(t *testing.T) {
	m, mux := newFakeManager(t)
	mux.HandleFunc("/channel/ops", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("unknown contract version"))
	})

	op, _, err := m.NextOp(context.Background(), "telegram", 5)
	if err == nil {
		t.Fatal("expected an error for a 400 response")
	}
	if !strings.Contains(err.Error(), "400") {
		t.Fatalf("error %q does not name the status", err)
	}
	if op != nil {
		t.Fatalf("op = %+v, want nil on error", op)
	}
}

// Vocabulary fetches the list of what may be typed, unfiltered — this adapter
// decides nothing about what its surface can express (channel-adapter.md,
// GET /channel/vocabulary).
func TestVocabularyFetchesTheEntryList(t *testing.T) {
	m, mux := newFakeManager(t)
	mux.HandleFunc("/channel/vocabulary", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Vocabulary{
			Revision: "rev-3",
			Entries: []VocabularyEntry{
				{Kind: "pipeline", Name: "triage", Description: "triage pipeline", Position: "general"},
			},
		})
	})

	v, err := m.Vocabulary(context.Background())
	if err != nil {
		t.Fatalf("Vocabulary: %v", err)
	}
	if v.Revision != "rev-3" {
		t.Fatalf("Revision = %q", v.Revision)
	}
	if len(v.Entries) != 1 || v.Entries[0].Name != "triage" {
		t.Fatalf("Entries = %+v", v.Entries)
	}
}

// Vocabulary maps a manager refusal to an error too.
func TestVocabularyOnARefusedRequestReturnsAnError(t *testing.T) {
	m, mux := newFakeManager(t)
	mux.HandleFunc("/channel/vocabulary", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})

	if _, err := m.Vocabulary(context.Background()); err == nil {
		t.Fatal("expected an error for a 500 response")
	}
}

// AckOp is the hand-over: a successful ack returns the delivery TTL the
// manager started (channel-adapter.md: "POST .../ack ... 200 {"deliveryTtlSeconds": 600}").
func TestAckOpReturnsTheDeliveryTTL(t *testing.T) {
	m, mux := newFakeManager(t)
	mux.HandleFunc("/channel/ops/send:conv-1:tg-ops:run-1/ack", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if got := r.URL.Query().Get("adapter"); got != "telegram" {
			t.Errorf("adapter = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]int{"deliveryTtlSeconds": 600})
	})

	ttl, err := m.AckOp(context.Background(), "telegram", "send:conv-1:tg-ops:run-1")
	if err != nil {
		t.Fatalf("AckOp: %v", err)
	}
	if ttl != 600*time.Second {
		t.Fatalf("ttl = %v, want 600s", ttl)
	}
}

// A 404 or 409 on the ack means the op is gone or held back — ErrOpNotOffered,
// never a generic error (channel-adapter.md OPS-18..OPS-23, "nothing to
// deliver now, and nothing to report").
func TestAckOpOnNotFoundOrConflictReportsOpNotOffered(t *testing.T) {
	cases := []struct {
		name   string
		status int
	}{
		{"not found", http.StatusNotFound},
		{"conflict", http.StatusConflict},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, mux := newFakeManager(t)
			mux.HandleFunc("/channel/ops/op-1/ack", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			})

			_, err := m.AckOp(context.Background(), "telegram", "op-1")
			if err == nil {
				t.Fatal("expected ErrOpNotOffered")
			}
			if !strings.Contains(err.Error(), ErrOpNotOffered.Error()) {
				t.Fatalf("err = %v, want ErrOpNotOffered", err)
			}
		})
	}
}

// Any other refusal surfaces as an ordinary error, not ErrOpNotOffered.
func TestAckOpOnAnOtherRefusalReturnsAGenericError(t *testing.T) {
	m, mux := newFakeManager(t)
	mux.HandleFunc("/channel/ops/op-1/ack", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})

	_, err := m.AckOp(context.Background(), "telegram", "op-1")
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), ErrOpNotOffered.Error()) {
		t.Fatalf("err = %v, should not be ErrOpNotOffered for a 500", err)
	}
}

// CompleteOp reports done (threadId) or failed (error), and nothing for a
// bare completion (channel-adapter.md: "{}  # done", "{"error": ...}  # failed").
func TestCompleteOpReportsDoneWithThreadID(t *testing.T) {
	m, mux := newFakeManager(t)
	var gotBody map[string]string
	mux.HandleFunc("/channel/ops/topic:conv-1:7c1e:tg-ops/done", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusNoContent)
	})

	if err := m.CompleteOp(context.Background(), "topic:conv-1:7c1e:tg-ops", "1187", ""); err != nil {
		t.Fatalf("CompleteOp: %v", err)
	}
	if gotBody["threadId"] != "1187" {
		t.Fatalf("body = %+v, want threadId 1187", gotBody)
	}
	if _, ok := gotBody["error"]; ok {
		t.Fatalf("body = %+v, must not carry error on success", gotBody)
	}
}

func TestCompleteOpReportsFailureWithError(t *testing.T) {
	m, mux := newFakeManager(t)
	var gotBody map[string]string
	mux.HandleFunc("/channel/ops/send:conv-1:tg-ops:run-7/done", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusNoContent)
	})

	if err := m.CompleteOp(context.Background(), "send:conv-1:tg-ops:run-7", "", "chat not found"); err != nil {
		t.Fatalf("CompleteOp: %v", err)
	}
	if gotBody["error"] != "chat not found" {
		t.Fatalf("body = %+v, want error", gotBody)
	}
	if _, ok := gotBody["threadId"]; ok {
		t.Fatalf("body = %+v, must not carry threadId on failure", gotBody)
	}
}

// Channels lists what this adapter serves, with each entry's opaque config.
func TestChannelsListsTheAdaptersChannels(t *testing.T) {
	m, mux := newFakeManager(t)
	mux.HandleFunc("/channel/channels", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("adapter"); got != "telegram" {
			t.Errorf("adapter = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]ChannelInfo{
			{Name: "ops-room", Config: json.RawMessage(`{"chatId":"123"}`), CredentialEnvPrefix: "AGENTOPS_CRED_TELEGRAM_"},
		})
	})

	chans, err := m.Channels(context.Background(), "telegram")
	if err != nil {
		t.Fatalf("Channels: %v", err)
	}
	if len(chans) != 1 || chans[0].Name != "ops-room" {
		t.Fatalf("chans = %+v", chans)
	}
	if chans[0].CredentialEnvPrefix != "AGENTOPS_CRED_TELEGRAM_" {
		t.Fatalf("CredentialEnvPrefix = %q", chans[0].CredentialEnvPrefix)
	}
}

// GetState/PutState persist adapter-side cursor state as a Channel annotation
// (channel-adapter.md: "GET/PUT /channel/state/{channel}/{key}").
func TestGetAndPutStateRoundTripAValue(t *testing.T) {
	m, mux := newFakeManager(t)
	stored := map[string]string{}
	mux.HandleFunc("/channel/state/ops-room/cursor", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			var in struct {
				Value string `json:"value"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			stored["cursor"] = in.Value
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"value": stored["cursor"]})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})

	if err := m.PutState(context.Background(), "ops-room", "cursor", "update-42"); err != nil {
		t.Fatalf("PutState: %v", err)
	}
	got, err := m.GetState(context.Background(), "ops-room", "cursor")
	if err != nil {
		t.Fatalf("GetState: %v", err)
	}
	if got != "update-42" {
		t.Fatalf("GetState = %q, want update-42", got)
	}
}

// GetState maps a refusal (e.g. no such channel) to an error.
func TestGetStateOnARefusalReturnsAnError(t *testing.T) {
	m, mux := newFakeManager(t)
	mux.HandleFunc("/channel/state/missing/cursor", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})

	if _, err := m.GetState(context.Background(), "missing", "cursor"); err == nil {
		t.Fatal("expected an error for a 404 response")
	}
}

// ReportStatus sets the channel's Ready condition
// (channel-adapter.md: "POST /channel/channels/{name}/status").
func TestReportStatusPostsTheReadyCondition(t *testing.T) {
	m, mux := newFakeManager(t)
	var got map[string]any
	mux.HandleFunc("/channel/channels/ops-room/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusNoContent)
	})

	if err := m.ReportStatus(context.Background(), "ops-room", false, "BadConfig", "chatId missing"); err != nil {
		t.Fatalf("ReportStatus: %v", err)
	}
	if got["ready"] != false {
		t.Fatalf("ready = %v, want false", got["ready"])
	}
	if got["reason"] != "BadConfig" {
		t.Fatalf("reason = %v", got["reason"])
	}
	if got["message"] != "chatId missing" {
		t.Fatalf("message = %v", got["message"])
	}
}

// ReportStatus maps a manager refusal to an error too.
func TestReportStatusOnARefusalReturnsAnError(t *testing.T) {
	m, mux := newFakeManager(t)
	mux.HandleFunc("/channel/channels/ops-room/status", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	})

	if err := m.ReportStatus(context.Background(), "ops-room", true, "", ""); err == nil {
		t.Fatal("expected an error for a 400 response")
	}
}

// TokenFunc, when set, is read on every request instead of the static Token —
// the console's own command credential, discovered after the process starts.
func TestBearerPrefersTokenFuncOverStaticToken(t *testing.T) {
	m, mux := newFakeManager(t)
	m.Token = "static-token"
	calls := 0
	m.TokenFunc = func() string {
		calls++
		return "dynamic-token"
	}
	var gotAuth string
	mux.HandleFunc("/channel/vocabulary", func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Vocabulary{})
	})

	if _, err := m.Vocabulary(context.Background()); err != nil {
		t.Fatalf("Vocabulary: %v", err)
	}
	if gotAuth != "Bearer dynamic-token" {
		t.Fatalf("Authorization = %q, want the TokenFunc value", gotAuth)
	}
	if calls == 0 {
		t.Fatal("TokenFunc was never called")
	}
}

// DoH surfaces the response headers alongside the decode, which NextOp relies
// on for the vocabulary revision — exercised directly here against a plain
// handler, beyond NextOp's own narrower path.
func TestDoHReturnsHeadersWithTheDecodedBody(t *testing.T) {
	m, mux := newFakeManager(t)
	mux.HandleFunc("/channel/vocabulary", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Test-Header", "abc")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Vocabulary{Revision: "rev-1"})
	})

	var v Vocabulary
	code, hdr, err := m.DoH(context.Background(), http.MethodGet, "/channel/vocabulary", nil, &v)
	if err != nil {
		t.Fatalf("DoH: %v", err)
	}
	if code != http.StatusOK {
		t.Fatalf("code = %d", code)
	}
	if hdr.Get("X-Test-Header") != "abc" {
		t.Fatalf("header missing from DoH result: %+v", hdr)
	}
	if v.Revision != "rev-1" {
		t.Fatalf("Revision = %q", v.Revision)
	}
}

// Do decodes a body that encodes to invalid JSON into an error, not a silent
// zero value.
func TestDoReturnsAnErrorWhenTheReplyBodyIsNotValidJSON(t *testing.T) {
	m, mux := newFakeManager(t)
	mux.HandleFunc("/channel/vocabulary", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{not json"))
	})

	var v Vocabulary
	if _, err := m.Do(context.Background(), http.MethodGet, "/channel/vocabulary", nil, &v); err == nil {
		t.Fatal("expected a decode error")
	}
}
