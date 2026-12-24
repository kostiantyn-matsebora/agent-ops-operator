package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/managerclient"
)

// ---- the reply lane --------------------------------------------------------
//
// A topic message is a REPLY (design D-h/D-i, channel-output-only): this
// adapter looks the topic up through GET /signal/threads and, found, posts a
// chat signal carrying both ids. replyManagerStub plays the manager's part
// of that exchange — the thread lookup, the inbound push, and the
// X-Agentops-managerclient.Signal-Contract header every /signal/* response carries, which
// is also how this adapter learns whether it may send a reply at all
// (design D-f).

type replyManagerStub struct {
	mu          sync.Mutex
	contract    string // "" sends no header at all — an "older manager"
	threads     map[string]managerclient.ThreadResult
	threadCalls int
	inboundSrc  string
	inbound     []managerclient.Signal
}

func (s *replyManagerStub) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /signal/sources", func(w http.ResponseWriter, _ *http.Request) {
		s.setHeader(w)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]managerclient.SourceInfo{})
	})
	mux.HandleFunc("GET /signal/threads", func(w http.ResponseWriter, r *http.Request) {
		s.setHeader(w)
		key := r.URL.Query().Get("channel") + "|" + r.URL.Query().Get("threadId")
		s.mu.Lock()
		s.threadCalls++
		res, ok := s.threads[key]
		s.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"no thread known"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	})
	mux.HandleFunc("POST /signal/inbound", func(w http.ResponseWriter, r *http.Request) {
		s.setHeader(w)
		var in struct {
			Source  string                 `json:"source"`
			Signals []managerclient.Signal `json:"signals"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &in)
		s.mu.Lock()
		s.inboundSrc = in.Source
		s.inbound = append(s.inbound, in.Signals...)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"queued":1}`))
	})
	return mux
}

func (s *replyManagerStub) setHeader(w http.ResponseWriter) {
	s.mu.Lock()
	v := s.contract
	s.mu.Unlock()
	if v != "" {
		w.Header().Set(managerclient.SignalContractHeader, v)
	}
}

func (s *replyManagerStub) setThread(channel, threadID string, res managerclient.ThreadResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.threads == nil {
		s.threads = map[string]managerclient.ThreadResult{}
	}
	s.threads[channel+"|"+threadID] = res
}

func (s *replyManagerStub) posted() (string, []managerclient.Signal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inboundSrc, append([]managerclient.Signal(nil), s.inbound...)
}

func (s *replyManagerStub) lookups() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.threadCalls
}

// replyAdapter wires an adapter against the stub and warms the version gate
// exactly as the registry loop would in production — one ordinary poll of
// GET /signal/sources, well before any reply ever needs to send one
// (Manager.ReadyForReplies's own doc comment).
func replyAdapter(t *testing.T, stub *replyManagerStub, cfg sourceConfig) (*adapter, *httptest.Server) {
	t.Helper()
	a, srv := coldReplyAdapter(t, stub, cfg)
	if _, err := a.mgr.Sources(context.Background(), "telegram"); err != nil {
		t.Fatalf("warm-up Sources call failed: %v", err)
	}
	return a, srv
}

// coldReplyAdapter wires an adapter against the stub without warming the
// version gate, for a test asserting what happens before that first poll.
func coldReplyAdapter(t *testing.T, stub *replyManagerStub, cfg sourceConfig) (*adapter, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(stub.handler())
	t.Cleanup(srv.Close)
	a := &adapter{
		mgr:      managerclient.NewManager(srv.URL, "tok"),
		sources:  map[string]servedSource{"tg-chat": {cfg: cfg}},
		reported: map[string]string{},
	}
	return a, srv
}

func postReply(a *adapter, raw string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	a.handleUpdate(rec, httptest.NewRequestWithContext(context.Background(), "POST", "/updates", strings.NewReader(raw)))
	return rec
}

const topicReply = `{"update_id":100,"message":{"message_id":55,"text":"status please",
	"chat":{"id":-1001},"from":{"id":42,"username":"operator"},
	"is_topic_message":true,"message_thread_id":42}}`

// A reply in a topic reaches its conversation: both ids travel on the posted
// signal, scoped to the channel the lookup used.
func TestReplyInATopicReachesItsConversation(t *testing.T) {
	stub := &replyManagerStub{contract: "2.7.0"}
	stub.setThread("telegram-ops", "42", managerclient.ThreadResult{ConversationID: "conv-abc", CorrelationID: "corr-abc"})
	cfg := sourceConfig{ChatID: "-1001", Channel: "telegram-ops"}
	a, _ := replyAdapter(t, stub, cfg)

	if rec := postReply(a, topicReply); rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	source, sigs := stub.posted()
	if source != "tg-chat" || len(sigs) != 1 {
		t.Fatalf("source=%q signals=%d", source, len(sigs))
	}
	sig := sigs[0]
	if sig.Kind != "chat" {
		t.Fatalf("kind = %q, want chat", sig.Kind)
	}
	if sig.InitiationID != "corr-abc" {
		t.Fatalf("initiationId = %q, want the looked-up correlationId", sig.InitiationID)
	}
	if sig.ConversationID != "conv-abc" {
		t.Fatalf("conversationId = %q, want the looked-up conversationId", sig.ConversationID)
	}
	if sig.Labels[labelChannel] != "telegram-ops" {
		t.Fatalf("%s = %q, want telegram-ops", labelChannel, sig.Labels[labelChannel])
	}
	if sig.Payload != "status please" {
		t.Fatalf("payload = %q", sig.Payload)
	}
}

// Two replies in one topic are two messages: same initiationId and
// conversationId (one conversation), different signalIds (two distinct
// messages, both delivered).
func TestTwoRepliesAreTwoMessages(t *testing.T) {
	stub := &replyManagerStub{contract: "2.7.0"}
	stub.setThread("telegram-ops", "42", managerclient.ThreadResult{ConversationID: "conv-abc", CorrelationID: "corr-abc"})
	cfg := sourceConfig{ChatID: "-1001", Channel: "telegram-ops"}
	a, _ := replyAdapter(t, stub, cfg)

	postReply(a, topicReply)
	second := `{"update_id":101,"message":{"message_id":56,"text":"and now?",
		"chat":{"id":-1001},"from":{"id":42},"is_topic_message":true,"message_thread_id":42}}`
	postReply(a, second)

	_, sigs := stub.posted()
	if len(sigs) != 2 {
		t.Fatalf("got %d signals, want 2", len(sigs))
	}
	if sigs[0].InitiationID != sigs[1].InitiationID || sigs[0].ConversationID != sigs[1].ConversationID {
		t.Fatalf("the two replies disagree about which conversation they address: %+v", sigs)
	}
	if sigs[0].SignalID == sigs[1].SignalID {
		t.Fatalf("two distinct messages share one signalId %q", sigs[0].SignalID)
	}
}

// A re-delivered update (the router replaying it after a crash) is one
// message: the same update_id must mint the same signalId both times, so the
// manager's own dedup collapses it to one managerclient.Signal.
func TestARedeliveredUpdateIsOneMessage(t *testing.T) {
	stub := &replyManagerStub{contract: "2.7.0"}
	stub.setThread("telegram-ops", "42", managerclient.ThreadResult{ConversationID: "conv-abc", CorrelationID: "corr-abc"})
	cfg := sourceConfig{ChatID: "-1001", Channel: "telegram-ops"}
	a, _ := replyAdapter(t, stub, cfg)

	postReply(a, topicReply)
	postReply(a, topicReply) // replayed, byte for byte

	_, sigs := stub.posted()
	if len(sigs) != 2 {
		t.Fatalf("got %d posts, want 2 (dedup is the manager's job, not this adapter's)", len(sigs))
	}
	if sigs[0].SignalID != sigs[1].SignalID {
		t.Fatalf("a replayed update minted two different signalIds: %q vs %q", sigs[0].SignalID, sigs[1].SignalID)
	}
}

// A message in a topic no conversation holds: the lookup answers 404,
// nothing is posted, and the update is dropped with no error surfaced to
// the router (still 204).
func TestMessageInAnUnknownTopicIsDropped(t *testing.T) {
	stub := &replyManagerStub{contract: "2.7.0"}
	cfg := sourceConfig{ChatID: "-1001", Channel: "telegram-ops"}
	a, _ := replyAdapter(t, stub, cfg)

	rec := postReply(a, topicReply)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if _, sigs := stub.posted(); len(sigs) != 0 {
		t.Fatalf("an unknown topic posted %d signals, want 0", len(sigs))
	}
}

// An unapproved sender is dropped before any lookup — the manager is never
// even asked about the topic.
func TestReplyUnapprovedSenderIsDroppedBeforeAnyLookup(t *testing.T) {
	stub := &replyManagerStub{contract: "2.7.0"}
	stub.setThread("telegram-ops", "42", managerclient.ThreadResult{ConversationID: "conv-abc", CorrelationID: "corr-abc"})
	cfg := sourceConfig{ChatID: "-1001", Channel: "telegram-ops", Approvers: []int64{7}}
	a, _ := replyAdapter(t, stub, cfg)

	postReply(a, topicReply) // from id 42, not approver 7
	if n := stub.lookups(); n != 0 {
		t.Fatalf("unapproved sender's update reached the thread lookup %d times, want 0", n)
	}
	if _, sigs := stub.posted(); len(sigs) != 0 {
		t.Fatalf("unapproved sender's update posted %d signals, want 0", len(sigs))
	}
}

// A reply to a Closed conversation: the lookup answers with the same two ids
// it would for any open one — this adapter has no way to see a conversation's
// phase, only the ids GET /signal/threads returns — so it posts the signal
// exactly as TestReplyInATopicReachesItsConversation. The drop (reason
// conversation_closed) and the closed-thread notice are entirely the
// manager's doing, after this signal reaches it; this adapter posts nothing
// extra either way.
func TestReplyToAClosedConversationStillJustPostsTheSignal(t *testing.T) {
	stub := &replyManagerStub{contract: "2.7.0"}
	stub.setThread("telegram-ops", "42", managerclient.ThreadResult{ConversationID: "conv-closed", CorrelationID: "corr-closed"})
	cfg := sourceConfig{ChatID: "-1001", Channel: "telegram-ops"}
	a, _ := replyAdapter(t, stub, cfg)

	rec := postReply(a, topicReply)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	_, sigs := stub.posted()
	if len(sigs) != 1 || sigs[0].ConversationID != "conv-closed" {
		t.Fatalf("signals = %+v, want exactly one addressing conv-closed", sigs)
	}
}

// ---- the version gate (design D-f) -----------------------------------------

// An older manager — one whose every response carries no
// X-Agentops-managerclient.Signal-Contract header at all — gets no reply: this adapter
// never even calls the thread lookup, since it has never seen a contract
// recent enough to carry conversationId.
func TestOlderManagerProducesNoReply(t *testing.T) {
	stub := &replyManagerStub{} // no contract header, ever
	stub.setThread("telegram-ops", "42", managerclient.ThreadResult{ConversationID: "conv-abc", CorrelationID: "corr-abc"})
	cfg := sourceConfig{ChatID: "-1001", Channel: "telegram-ops"}
	a, _ := replyAdapter(t, stub, cfg) // the warm-up call itself sees no header

	rec := postReply(a, topicReply)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if n := stub.lookups(); n != 0 {
		t.Fatalf("an unready adapter called the thread lookup %d times, want 0", n)
	}
	if _, sigs := stub.posted(); len(sigs) != 0 {
		t.Fatalf("an unready adapter posted %d signals, want 0", len(sigs))
	}
}

// The general surface is unaffected by the version gate: against that same
// older manager, a no-topic message still originates exactly as today.
func TestOlderManagerStillAcceptsANewRequest(t *testing.T) {
	stub := &replyManagerStub{} // no contract header, ever
	cfg := sourceConfig{ChatID: "-1001", Channel: "telegram-ops"}
	a, _ := replyAdapter(t, stub, cfg)

	rec := postReply(a, `{"update_id":200,"message":{"message_id":1,"text":"new request",
		"chat":{"id":-1001},"from":{"id":42}}}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	source, sigs := stub.posted()
	if source != "tg-chat" || len(sigs) != 1 {
		t.Fatalf("source=%q signals=%d, want the new request to originate normally", source, len(sigs))
	}
	if sigs[0].ConversationID != "" {
		t.Fatalf("a new request must carry no conversationId, got %q", sigs[0].ConversationID)
	}
}

// With no warm-up call at all — the very first thing this process ever does
// is receive a topic message — the gate still holds: nothing has been seen
// yet, which must read exactly like an older manager, not like readiness.
func TestNoPriorContractSeenHoldsBackAReply(t *testing.T) {
	stub := &replyManagerStub{contract: "2.7.0"}
	stub.setThread("telegram-ops", "42", managerclient.ThreadResult{ConversationID: "conv-abc", CorrelationID: "corr-abc"})
	cfg := sourceConfig{ChatID: "-1001", Channel: "telegram-ops"}
	a, _ := coldReplyAdapter(t, stub, cfg)

	postReply(a, topicReply)
	if n := stub.lookups(); n != 0 {
		t.Fatalf("called the thread lookup %d times before ever seeing the contract header, want 0", n)
	}
	if _, sigs := stub.posted(); len(sigs) != 0 {
		t.Fatalf("posted %d signals before ever seeing the contract header, want 0", len(sigs))
	}
}

// ---- a tap on a control inside a topic -------------------------------------

// A tap on a control inside a topic takes the same reply path as a typed
// message, carrying the command the control stands for as the signal's text.
func TestSelectionInsideATopicReachesItsConversation(t *testing.T) {
	stub := &replyManagerStub{contract: "2.7.0"}
	stub.setThread("telegram-ops", "42", managerclient.ThreadResult{ConversationID: "conv-abc", CorrelationID: "corr-abc"})
	cfg := sourceConfig{ChatID: "-1001", Channel: "telegram-ops"}
	a, _ := replyAdapter(t, stub, cfg)

	raw := `{"update_id":300,"callback_query":{"id":"cb-topic-1","data":"p:close",
		"from":{"id":42},"message":{"message_id":9,"chat":{"id":-1001},
		"is_topic_message":true,"message_thread_id":42}}}`
	rec := postReply(a, raw)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	_, sigs := stub.posted()
	if len(sigs) != 1 {
		t.Fatalf("got %d signals, want 1", len(sigs))
	}
	if sigs[0].Payload != "/close" {
		t.Fatalf("payload = %q, want /close", sigs[0].Payload)
	}
	if sigs[0].ConversationID != "conv-abc" || sigs[0].InitiationID != "corr-abc" {
		t.Fatalf("signal = %+v, want it addressed to conv-abc/corr-abc", sigs[0])
	}
}

// A tap arriving with no chat on its attached message (a malformed or
// stripped update) is dropped rather than looked up — there is nothing to
// match a source against.
func TestSelectionInsideATopicWithNoChatIsDropped(t *testing.T) {
	stub := &replyManagerStub{contract: "2.7.0"}
	stub.setThread("telegram-ops", "42", managerclient.ThreadResult{ConversationID: "conv-abc", CorrelationID: "corr-abc"})
	cfg := sourceConfig{ChatID: "-1001", Channel: "telegram-ops"}
	a, _ := replyAdapter(t, stub, cfg)

	raw := `{"update_id":301,"callback_query":{"id":"cb-topic-2","data":"p:close",
		"from":{"id":42},"message":{"message_id":9,
		"is_topic_message":true,"message_thread_id":42}}}`
	rec := postReply(a, raw)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if n := stub.lookups(); n != 0 {
		t.Fatalf("a chat-less tap called the thread lookup %d times, want 0", n)
	}
	if _, sigs := stub.posted(); len(sigs) != 0 {
		t.Fatalf("a chat-less tap posted %d signals, want 0", len(sigs))
	}
}

// A tap carrying data this adapter never minted (no ChoicePrefix, or the
// prefix with nothing after it) is not a control this adapter offered, and is
// dropped before any source or approval check.
func TestSelectionInsideATopicWithForeignDataIsDropped(t *testing.T) {
	cases := []struct {
		name string
		data string
	}{
		{"no prefix at all", "close"},
		{"the prefix with nothing after it", ChoicePrefix},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := &replyManagerStub{contract: "2.7.0"}
			stub.setThread("telegram-ops", "42", managerclient.ThreadResult{ConversationID: "conv-abc", CorrelationID: "corr-abc"})
			cfg := sourceConfig{ChatID: "-1001", Channel: "telegram-ops"}
			a, _ := replyAdapter(t, stub, cfg)

			raw := `{"update_id":302,"callback_query":{"id":"cb-topic-3","data":"` + tc.data + `",
				"from":{"id":42},"message":{"message_id":9,"chat":{"id":-1001},
				"is_topic_message":true,"message_thread_id":42}}}`
			rec := postReply(a, raw)
			if rec.Code != http.StatusNoContent {
				t.Fatalf("status = %d, want 204", rec.Code)
			}
			if n := stub.lookups(); n != 0 {
				t.Fatalf("foreign callback data called the thread lookup %d times, want 0", n)
			}
			if _, sigs := stub.posted(); len(sigs) != 0 {
				t.Fatalf("foreign callback data posted %d signals, want 0", len(sigs))
			}
		})
	}
}

// A tap on a chat this adapter serves no source for is dropped: there is no
// config to carry a channel or approver list, so nothing is looked up.
func TestSelectionInsideATopicOnAnUnservedChatIsDropped(t *testing.T) {
	stub := &replyManagerStub{contract: "2.7.0"}
	stub.setThread("telegram-ops", "42", managerclient.ThreadResult{ConversationID: "conv-abc", CorrelationID: "corr-abc"})
	cfg := sourceConfig{ChatID: "-1001", Channel: "telegram-ops"}
	a, _ := replyAdapter(t, stub, cfg)

	raw := `{"update_id":303,"callback_query":{"id":"cb-topic-4","data":"p:close",
		"from":{"id":42},"message":{"message_id":9,"chat":{"id":-9999},
		"is_topic_message":true,"message_thread_id":42}}}`
	rec := postReply(a, raw)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if n := stub.lookups(); n != 0 {
		t.Fatalf("a tap on an unserved chat called the thread lookup %d times, want 0", n)
	}
	if _, sigs := stub.posted(); len(sigs) != 0 {
		t.Fatalf("a tap on an unserved chat posted %d signals, want 0", len(sigs))
	}
}

// An unapproved tap in a topic is dropped before any lookup, mirroring the
// reply lane's own unapproved-sender rule.
func TestSelectionInsideATopicUnapprovedSenderIsDroppedBeforeAnyLookup(t *testing.T) {
	stub := &replyManagerStub{contract: "2.7.0"}
	stub.setThread("telegram-ops", "42", managerclient.ThreadResult{ConversationID: "conv-abc", CorrelationID: "corr-abc"})
	cfg := sourceConfig{ChatID: "-1001", Channel: "telegram-ops", Approvers: []int64{7}}
	a, _ := replyAdapter(t, stub, cfg)

	raw := `{"update_id":304,"callback_query":{"id":"cb-topic-5","data":"p:close",
		"from":{"id":42},"message":{"message_id":9,"chat":{"id":-1001},
		"is_topic_message":true,"message_thread_id":42}}}`
	rec := postReply(a, raw)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if n := stub.lookups(); n != 0 {
		t.Fatalf("unapproved sender's tap reached the thread lookup %d times, want 0", n)
	}
	if _, sigs := stub.posted(); len(sigs) != 0 {
		t.Fatalf("unapproved sender's tap posted %d signals, want 0", len(sigs))
	}
}

// normalizeReplySelection's own first guard — no callback message at all —
// can never be reached through handle(), which only ever routes a callback
// query into this function once it has already confirmed cb.Message is set
// (main.go's own dispatch: "cb.Message != nil && cb.Message.IsTopicMessage").
// Calling it directly is the one way to exercise that guard, the same way
// main_test.go and this file already call a.handle directly rather than
// going through the HTTP layer.
func TestNormalizeReplySelectionWithNoCallbackMessageIsDropped(t *testing.T) {
	stub := &replyManagerStub{contract: "2.7.0"}
	cfg := sourceConfig{ChatID: "-1001", Channel: "telegram-ops"}
	a, _ := replyAdapter(t, stub, cfg)

	upd := tgUpdate{UpdateID: 305, CallbackQuery: &struct {
		ID      string     `json:"id"`
		Data    string     `json:"data"`
		From    *tgFrom    `json:"from"`
		Message *tgMessage `json:"message"`
	}{ID: "cb-topic-6", Data: "p:close"}}

	_, _, ok := a.normalizeReplySelection(context.Background(), upd)
	if ok {
		t.Fatalf("normalizeReplySelection succeeded with no callback message")
	}
}
