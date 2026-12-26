package signal_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/signal"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/signal/contract"
)

// fakeManager records every /signal/inbound body and answers with status/body.
type fakeManager struct {
	mu     sync.Mutex
	bodies []map[string]any
	auth   []string
	status int
	reply  string
	// contract is the X-Agentops-Signal-Contract value every response carries.
	// Empty means a manager that predates the header (COMPAT-7).
	contract string
}

func (f *fakeManager) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		status, reply, contractVer := f.status, f.reply, f.contract
		f.mu.Unlock()
		if contractVer != "" {
			w.Header().Set("X-Agentops-Signal-Contract", contractVer)
		}
		if r.URL.Path == "/signal/sources" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.bodies = append(f.bodies, body)
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		f.mu.Unlock()
		if r.URL.Path != "/signal/inbound" {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		if status == 0 {
			status = http.StatusAccepted
			if reply == "" {
				reply = `{"queued":1}`
			}
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	})
}

func (f *fakeManager) signals(t *testing.T) []map[string]any {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, b := range f.bodies {
		for _, s := range b["signals"].([]any) {
			out = append(out, s.(map[string]any))
		}
	}
	return out
}

func newSubmitter(t *testing.T, f *fakeManager) contract.Submitter {
	t.Helper()
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	return signal.New(&core.Config{ManagerURL: srv.URL, SignalAdapterToken: "sig-token", SignalSourceName: "console"})
}

func TestStartPostsAChatSignalAsTheSignalIdentity(t *testing.T) {
	f := &fakeManager{contract: "2.7.0"}
	s := newSubmitter(t, f)
	res, err := s.Start(context.Background(), contract.StartRequest{Channel: "console", Sender: "alice", Reader: "r1", Task: "check the pods"})
	if err != nil || res.DropReason != "" {
		t.Fatalf("Start = %+v, %v", res, err)
	}
	sig := f.signals(t)[0]
	labels := sig["labels"].(map[string]any)
	if sig["kind"] != "chat" || sig["payload"] != "check the pods" || sig["reader"] != "r1" ||
		labels["agentops.dev/channel"] != "console" || labels["agentops.dev/sender"] != "alice" {
		t.Fatalf("signal = %v", sig)
	}
	if id, _ := sig["initiationId"].(string); !strings.HasPrefix(id, "console-") {
		t.Fatalf("a start with no initiation id must mint one, got %v", sig["initiationId"])
	}
	if _, has := sig["conversationId"]; has {
		t.Fatal("a start must stay unaddressed")
	}
	if f.bodies[0]["source"] != "console" || f.auth[0] != "Bearer sig-token" {
		t.Fatalf("source/auth = %v / %v", f.bodies[0]["source"], f.auth[0])
	}
}

func TestStartReportsTheManagersDropReasonNotAnError(t *testing.T) {
	f := &fakeManager{contract: "2.7.0", reply: `{"queued":0,"reason":"source console is not claimed"}`}
	res, err := newSubmitter(t, f).Start(context.Background(), contract.StartRequest{Channel: "console", Task: "x"})
	if err != nil || res.DropReason != "source console is not claimed" {
		t.Fatalf("Start = %+v, %v", res, err)
	}
}

func TestStartKeepsASuppliedInitiationIDVerbatim(t *testing.T) {
	f := &fakeManager{contract: "2.7.0"}
	_, _ = newSubmitter(t, f).Start(context.Background(), contract.StartRequest{Channel: "console", Task: "x", InitiationID: "mine-1"})
	if got := f.signals(t)[0]["initiationId"]; got != "mine-1" {
		t.Fatalf("initiationId = %v", got)
	}
}

func TestReplyCarriesTheCorrelationIDVerbatimAndTheConversationID(t *testing.T) {
	f := &fakeManager{contract: "2.7.0"}
	err := newSubmitter(t, f).Reply(context.Background(), contract.ReplyRequest{
		Channel: "console", CorrelationID: "corr-7", ConversationID: "conv-uid-9", Sender: "alice", Text: "yes, go on",
	})
	if err != nil {
		t.Fatal(err)
	}
	sig := f.signals(t)[0]
	if sig["initiationId"] != "corr-7" || sig["conversationId"] != "conv-uid-9" || sig["payload"] != "yes, go on" {
		t.Fatalf("signal = %v", sig)
	}
	if id, _ := sig["signalId"].(string); id == "" || id == "corr-7" {
		t.Fatalf("a reply needs a signalId of its own, got %v", sig["signalId"])
	}
}

// ADP-3: the adapter holds the state to dedup and must not use it.
func TestTwoIdenticalRepliesArePostedAsTwoSignals(t *testing.T) {
	f := &fakeManager{contract: "2.7.0"}
	s := newSubmitter(t, f)
	req := contract.ReplyRequest{Channel: "console", CorrelationID: "c", ConversationID: "i", Text: "again"}
	for range 2 {
		if err := s.Reply(context.Background(), req); err != nil {
			t.Fatal(err)
		}
	}
	got := f.signals(t)
	if len(got) != 2 {
		t.Fatalf("posted %d signals, want 2", len(got))
	}
	if got[0]["signalId"] == got[1]["signalId"] {
		t.Fatalf("both messages carry signalId %v", got[0]["signalId"])
	}
}

func TestTheManagers409IsTheTypedConflict(t *testing.T) {
	f := &fakeManager{contract: "2.7.0", status: http.StatusConflict, reply: `{"error":"conversation predates correlation ids"}`}
	err := newSubmitter(t, f).Reply(context.Background(), contract.ReplyRequest{Channel: "console", CorrelationID: "c", ConversationID: "i", Text: "x"})
	if !errors.Is(err, contract.ErrConflict) || !strings.Contains(err.Error(), "predates correlation ids") {
		t.Fatalf("err = %v, want ErrConflict carrying the manager's words", err)
	}
}

func TestTheManagers404IsTheTypedNotFound(t *testing.T) {
	f := &fakeManager{contract: "2.7.0", status: http.StatusNotFound, reply: `{"error":"no such source"}`}
	_, err := newSubmitter(t, f).Start(context.Background(), contract.StartRequest{Channel: "console", Task: "x"})
	if !errors.Is(err, contract.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestAnotherFailureIsNotMistakenForAConflict(t *testing.T) {
	f := &fakeManager{contract: "2.7.0", status: http.StatusInternalServerError}
	err := newSubmitter(t, f).Reply(context.Background(), contract.ReplyRequest{Channel: "console", CorrelationID: "c", ConversationID: "i", Text: "x"})
	if err == nil || errors.Is(err, contract.ErrConflict) || errors.Is(err, contract.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestNothingIsPostedWhenARequestCannotBeRouted(t *testing.T) {
	f := &fakeManager{contract: "2.7.0"}
	s := newSubmitter(t, f)
	ctx := context.Background()
	cases := map[string]error{
		"start without a channel":     second(s.Start(ctx, contract.StartRequest{Task: "x"})),
		"reply without a channel":     s.Reply(ctx, contract.ReplyRequest{CorrelationID: "c", ConversationID: "i"}),
		"reply without correlationId": s.Reply(ctx, contract.ReplyRequest{Channel: "console", ConversationID: "i"}),
		"reply without conversation":  s.Reply(ctx, contract.ReplyRequest{Channel: "console", CorrelationID: "c"}),
	}
	want := map[string]error{
		"start without a channel": contract.ErrNoChannel, "reply without a channel": contract.ErrNoChannel,
		"reply without correlationId": contract.ErrNoCorrelation, "reply without conversation": contract.ErrNoCorrelation,
	}
	for name, err := range cases {
		if !errors.Is(err, want[name]) {
			t.Errorf("%s: err = %v, want %v", name, err, want[name])
		}
	}
	if n := len(f.signals(t)); n != 0 {
		t.Fatalf("%d signals posted for unroutable requests", n)
	}
}

func second(_ contract.StartResult, err error) error { return err }

func TestWithoutASignalIdentityEveryCallSaysSo(t *testing.T) {
	s := signal.New(&core.Config{ManagerURL: "http://unused.invalid"})
	if s.Available() || s.Source() != "" {
		t.Fatal("a console with no signal token reports itself available")
	}
	if _, err := s.Start(context.Background(), contract.StartRequest{Channel: "console"}); !errors.Is(err, contract.ErrNoIdentity) {
		t.Fatalf("Start err = %v", err)
	}
	if err := s.Reply(context.Background(), contract.ReplyRequest{Channel: "console"}); !errors.Is(err, contract.ErrNoIdentity) {
		t.Fatalf("Reply err = %v", err)
	}
}

func TestAnAcceptedReplyWithAnEmptyBodyIsNotAFailure(t *testing.T) {
	f := &fakeManager{contract: "2.7.0", status: http.StatusAccepted}
	if err := newSubmitter(t, f).Reply(context.Background(), contract.ReplyRequest{Channel: "console", CorrelationID: "c", ConversationID: "i", Text: "x"}); err != nil {
		t.Fatalf("an accepted reply reported %v, and a retry would post it twice", err)
	}
}

// COMPAT-7: a reply is held back until a /signal/* response has named
// contract 2.7.0 or later, and a start teaches the version for the next reply.
func TestAReplyIsHeldBackUntilTheManagerReportsTheContract(t *testing.T) {
	f := &fakeManager{contract: "2.6.0"}
	s := newSubmitter(t, f)
	req := contract.ReplyRequest{Channel: "console", CorrelationID: "c", ConversationID: "i", Text: "x"}
	if err := s.Reply(context.Background(), req); !errors.Is(err, contract.ErrManagerTooOld) {
		t.Fatalf("err = %v, want ErrManagerTooOld", err)
	}
	if n := len(f.signals(t)); n != 0 {
		t.Fatalf("%d signals posted to an old manager", n)
	}
	// A start is unaddressed and allowed, and its response teaches 2.7.0.
	f.mu.Lock()
	f.contract = "2.7.0"
	f.mu.Unlock()
	if _, err := s.Start(context.Background(), contract.StartRequest{Channel: "console", Task: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Reply(context.Background(), req); err != nil {
		t.Fatalf("reply after the version was seen: %v", err)
	}
}

func TestAReplyIsHeldBackWhenNoContractHeaderWasEverSeen(t *testing.T) {
	f := &fakeManager{}
	s := newSubmitter(t, f)
	if err := s.Reply(context.Background(), contract.ReplyRequest{Channel: "console", CorrelationID: "c", ConversationID: "i", Text: "x"}); !errors.Is(err, contract.ErrManagerTooOld) {
		t.Fatalf("err = %v, want ErrManagerTooOld", err)
	}
	if n := len(f.signals(t)); n != 0 {
		t.Fatalf("%d signals posted with no contract seen", n)
	}
}
