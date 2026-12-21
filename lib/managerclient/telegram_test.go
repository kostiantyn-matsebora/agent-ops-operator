package managerclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Manager.do had three untested branches (json.Marshal, request
// construction, and the transport error) plus its two callers (Sources,
// ReportStatus) at 0% -- refreshSources is the only production caller and it
// was itself untested. These exercise the client directly, the same way
// channel-telegram's errorpaths_test.go drives its Manager against real
// httptest servers rather than a mock transport.

// do's json.Marshal branch: every real caller passes a marshalable payload,
// so this is the only way to reach it -- a channel value fails to encode.
func TestDoReturnsAnErrorWhenTheBodyCannotBeMarshaled(t *testing.T) {
	m := NewManager("http://example.invalid", "tok")
	if err := m.do(context.Background(), "POST", "/x", make(chan int), nil); err == nil {
		t.Fatal("want an error for an unmarshalable body")
	}
}

// do's http.NewRequestWithContext branch: a method containing a space is not
// a valid HTTP token and is rejected before any network I/O.
func TestDoReturnsAnErrorWhenTheRequestCannotBeBuilt(t *testing.T) {
	m := NewManager("http://example.invalid", "tok")
	if err := m.do(context.Background(), "BAD METHOD", "/x", nil, nil); err == nil {
		t.Fatal("want an error for an invalid method")
	}
}

// do's HTTP.Do branch: nothing listens on this loopback port, so the dial
// itself fails -- a real network error, not a stand-in for one.
func TestDoReturnsAnErrorWhenTheServerIsUnreachable(t *testing.T) {
	m := NewManager("http://127.0.0.1:1", "tok")
	if err := m.do(context.Background(), "GET", "/x", nil, nil); err == nil {
		t.Fatal("want a connection error")
	}
}

// do's out!=nil-but-204 branch: a 204 with a decode target must be skipped
// rather than fed to json.Decode against an empty body.
func TestDoSkipsDecodingOnNoContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	m := NewManager(srv.URL, "tok")
	var out []SourceInfo
	if err := m.do(context.Background(), "GET", "/x", nil, &out); err != nil {
		t.Fatalf("204 with a decode target must not error: %v", err)
	}
}

// Sources is the GET half of the contract -- untested at 0% because only
// refreshSources calls it. Pins the query string, the auth header and the
// decoded shape.
func TestSourcesBuildsTheRequestAndDecodesTheList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/signal/sources" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("adapter"); got != "telegram" {
			t.Fatalf("adapter query = %q, want telegram", got)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Fatalf("authorization = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]SourceInfo{{Name: "tg-chat", Config: json.RawMessage(`{"chatId":"1"}`)}})
	}))
	defer srv.Close()

	m := NewManager(srv.URL, "tok")
	out, err := m.Sources(context.Background(), "telegram")
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0].Name != "tg-chat" {
		t.Fatalf("out = %+v", out)
	}
}

// do's resp.StatusCode>=400 branch, through the public Sources call so the
// error text is what a real caller actually sees.
func TestSourcesSurfacesTheServersErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("nope"))
	}))
	defer srv.Close()

	m := NewManager(srv.URL, "tok")
	if _, err := m.Sources(context.Background(), "telegram"); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err = %v, want it to name the 403 status", err)
	}
}

// ---- the reply lane's own manager-client pieces ----------------------------

// LookupThread's success path: the path/query it builds and the two fields
// it decodes, nothing else.
func TestLookupThreadBuildsTheRequestAndDecodesTheIDs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/signal/threads" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("channel"); got != "telegram-ops" {
			t.Fatalf("channel query = %q", got)
		}
		if got := r.URL.Query().Get("threadId"); got != "42" {
			t.Fatalf("threadId query = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ThreadResult{ConversationID: "conv-1", CorrelationID: "corr-1"})
	}))
	defer srv.Close()

	m := NewManager(srv.URL, "tok")
	out, err := m.LookupThread(context.Background(), "telegram-ops", "42")
	if err != nil {
		t.Fatal(err)
	}
	if out.ConversationID != "conv-1" || out.CorrelationID != "corr-1" {
		t.Fatalf("out = %+v", out)
	}
}

// LookupThread's two negative answers, both collapsed to ErrThreadUnknown —
// the contract is deliberate that neither tells an adapter apart from the
// other.
func TestLookupThreadCollapsesNotFoundAndConflict(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusConflict} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"nope"}`))
		}))
		m := NewManager(srv.URL, "tok")
		_, err := m.LookupThread(context.Background(), "c", "1")
		srv.Close()
		if !errors.Is(err, ErrThreadUnknown) {
			t.Fatalf("status %d: err = %v, want ErrThreadUnknown", status, err)
		}
	}
}

// A genuine transport failure is a real error, not ErrThreadUnknown.
func TestLookupThreadSurfacesATransportError(t *testing.T) {
	m := NewManager("http://127.0.0.1:1", "tok")
	_, err := m.LookupThread(context.Background(), "c", "1")
	if err == nil || errors.Is(err, ErrThreadUnknown) {
		t.Fatalf("err = %v, want a transport error distinct from ErrThreadUnknown", err)
	}
}

// The version gate: unseen and seen-but-old both read as not ready, and the
// header only ever moves forward — a response with no header at all leaves
// a prior good reading untouched.
func TestReadyForRepliesTracksTheContractHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v := r.URL.Query().Get("v"); v != "" {
			w.Header().Set(SignalContractHeader, v)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	m := NewManager(srv.URL, "tok")

	if m.ReadyForReplies() {
		t.Fatal("a manager never spoken to must not be ready for replies")
	}
	if err := m.do(context.Background(), "GET", "/x?v=2.6.0", nil, nil); err != nil {
		t.Fatal(err)
	}
	if m.ReadyForReplies() {
		t.Fatal("a contract older than 2.7.0 must not be ready for replies")
	}
	if err := m.do(context.Background(), "GET", "/x?v=2.7.0", nil, nil); err != nil {
		t.Fatal(err)
	}
	if !m.ReadyForReplies() {
		t.Fatal("a contract at exactly 2.7.0 must be ready for replies")
	}
	if err := m.do(context.Background(), "GET", "/x", nil, nil); err != nil { // no header this time
		t.Fatal(err)
	}
	if !m.ReadyForReplies() {
		t.Fatal("a response with no header must not erase a prior good reading")
	}
}

func TestVersionAtLeast(t *testing.T) {
	cases := []struct {
		have, want string
		want2      bool
	}{
		{"", "2.7.0", false},
		{"2.7.0", "2.7.0", true},
		{"2.7.1", "2.7.0", true},
		{"2.6.9", "2.7.0", false},
		{"3.0.0", "2.7.0", true},
		{"2.7", "2.7.0", true},
	}
	for _, c := range cases {
		if got := versionAtLeast(c.have, c.want); got != c.want2 {
			t.Errorf("versionAtLeast(%q, %q) = %v, want %v", c.have, c.want, got, c.want2)
		}
	}
}

// ReportStatus is the POST half of the contract, also 0% covered before this
// -- only refreshSources called it. Pins the path and the JSON body shape.
func TestReportStatusPostsTheCondition(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/signal/sources/tg-chat/status" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatal(err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	m := NewManager(srv.URL, "tok")
	if err := m.ReportStatus(context.Background(), "tg-chat", true, "AdapterReady", "ok"); err != nil {
		t.Fatal(err)
	}
	if gotBody["ready"] != true || gotBody["reason"] != "AdapterReady" || gotBody["message"] != "ok" {
		t.Fatalf("body = %v", gotBody)
	}
}
