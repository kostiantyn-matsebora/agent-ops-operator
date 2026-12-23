package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/channelclient"
)

// testAdapter stands in for the manager. It fails the test outright if
// anything ever reaches /channel/inbound — that route is retired
// (channel-output-only, design D-h), and this adapter holds no signal
// identity to post one with in the first place.
func testAdapter(t *testing.T, channels map[string]channelConfig) *adapter {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/channel/inbound" {
			t.Fatalf("channels/telegram must never call the retired %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)

	a := &adapter{
		mgr:      channelclient.NewManager(srv.URL, "test-token"),
		channels: map[string]servedChannel{},
		reported: map[string]string{},
		clients:  map[string]*Telegram{},
	}
	for name, cfg := range channels {
		a.channels[name] = servedChannel{cfg: cfg}
	}
	return a
}

// TestOffsetRoundTripsThroughTheStateAPI: the router delegates persistence
// here, and this adapter writes it to the Channel annotation via the contract.
func TestOffsetRoundTripsThroughTheStateAPI(t *testing.T) {
	var putPath, putValue string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]string{"value": "900"})
		case http.MethodPut:
			putPath = r.URL.Path
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			putValue = in["value"]
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	a := &adapter{
		mgr:      channelclient.NewManager(srv.URL, "test-token"),
		channels: map[string]servedChannel{"telegram-ops": {cfg: channelConfig{ChatID: "-1001"}}},
		reported: map[string]string{},
	}
	h := a.handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/offset", nil))
	var out map[string]string
	_ = json.NewDecoder(rec.Body).Decode(&out)
	if out["value"] != "900" {
		t.Fatalf("GET /offset = %v, want 900", out)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/offset",
		strings.NewReader(`{"value":"901"}`)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("PUT /offset = %d, want 204", rec.Code)
	}
	if putValue != "901" {
		t.Fatalf("persisted %q, want 901", putValue)
	}
	if putPath != "/channel/state/telegram-ops/telegram-offset" {
		t.Fatalf("persisted to %q", putPath)
	}
}

// TestAlreadyClosedTopicIsNotAFailure pins what the LIVE Bot API returns for a
// redelivered close-topic op. Telegram answers "Bad Request:
// TOPIC_NOT_MODIFIED" when the topic is already archived — TOPIC_CLOSED is a
// different case (posting into a closed topic). Treating either as a failure
// would make every at-least-once redelivery look broken.
func TestAlreadyClosedTopicIsNotAFailure(t *testing.T) {
	tolerated := []string{
		"telegram closeForumTopic: Bad Request: TOPIC_NOT_MODIFIED",
		"telegram closeForumTopic: Bad Request: TOPIC_CLOSED",
	}
	for _, msg := range tolerated {
		if !alreadyClosed(errors.New(msg)) {
			t.Errorf("must tolerate %q", msg)
		}
	}
	for _, msg := range []string{
		"telegram closeForumTopic: Bad Request: chat not found",
		"telegram closeForumTopic: Forbidden: bot is not a member",
	} {
		if alreadyClosed(errors.New(msg)) {
			t.Errorf("must report %q as a failure", msg)
		}
	}
}

// TestThreadNotFoundIsNotAFailureForDelete pins the OTHER shape a redelivered
// op gets: DeleteTopic's second call finds nothing left to delete at all,
// since the first call already removed it — unlike CloseTopic, whose archived
// topic still EXISTS (A10, A11).
func TestThreadNotFoundIsNotAFailureForDelete(t *testing.T) {
	if !threadNotFound(errors.New("telegram deleteForumTopic: Bad Request: message thread not found")) {
		t.Fatal("a redelivered delete must tolerate the topic already being gone")
	}
	if threadNotFound(errors.New("telegram deleteForumTopic: Forbidden: bot is not a member")) {
		t.Fatal("an unrelated failure must still be reported")
	}
}

// TestCompletedCloseTopicIsNeverReplayed pins A9's second half: a COMPLETED
// operation is answered again from memory on redelivery and never touches the
// Bot API a second time — riding the retry rule is for calls an operation is
// still MAKING, not for one the adapter already finished.
func TestCompletedCloseTopicIsNeverReplayed(t *testing.T) {
	fastReports(t)
	var calls []string
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, strings.TrimPrefix(r.URL.Path, "/telegram/call/"))
		_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
	}))
	defer tg.Close()

	tid := "42"
	op := channelclient.Op{ID: "close-1", Channel: "tg", Kind: "close-topic", ThreadID: &tid}
	a := &adapter{
		mgr: opAndFailingComplete(t, op), pace: newPacer(), completed: newCompletedOps(16),
		channels: map[string]servedChannel{"tg": {
			cfg: channelConfig{ChatID: "-100"}, gatewayURL: tg.URL, gatewayToken: "gw-token",
		}},
		reported: map[string]string{}, clients: map[string]*Telegram{},
	}
	a.completed.add("close-1", "") // already completed once

	a.pollOnce(context.Background())

	if len(calls) != 0 {
		t.Fatalf("a completed close-topic must not touch the Bot API again, got %v", calls)
	}
}

// delete-conversation: un-archive → post → re-archive.
//
// Every step is forced by the transport. A CLOSED forum topic refuses
// sendMessage, so the tombstone cannot be posted without reopening first; and
// leaving the topic open afterwards would invite replies into a conversation
// that no longer exists, which the manager drops because the thread maps to
// nothing.
func TestDeleteConversationReopensPostsAndClosesAgain(t *testing.T) {
	var calls []string
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, strings.TrimPrefix(r.URL.Path, "/telegram/call/"))
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1,"message_thread_id":42}}`))
	}))
	defer tg.Close()

	a := testAdapter(t, map[string]channelConfig{"tg": {ChatID: "-100"}})
	a.clients["|"] = NewTelegram(tg.URL, "gw-token")

	tid := "42"
	msg := channelclient.Message{Kind: channelclient.MsgNotice, Body: "This conversation has been deleted."}
	_, opErr := a.execute(context.Background(), &channelclient.Op{
		Kind: "delete-conversation", Channel: "tg", Conversation: "conv-1",
		ThreadID: &tid, Message: &msg,
	})
	if opErr != "" {
		t.Fatalf("delete-conversation: %s", opErr)
	}
	want := []string{"reopenForumTopic", "sendMessage", "closeForumTopic"}
	if len(calls) != len(want) {
		t.Fatalf("want %v, got %v", want, calls)
	}
	for i, c := range want {
		if calls[i] != c {
			t.Fatalf("call %d: want %s, got %s (all: %v)", i, c, calls[i], calls)
		}
	}
	// The topic itself must SURVIVE: the transcript above the tombstone is what
	// a person scrolls back to after an incident.
	for _, c := range calls {
		if c == "deleteForumTopic" {
			t.Fatal("the forum topic must not be deleted")
		}
	}
}

// A thread id is required: without one there is nothing to mark.
func TestDeleteConversationWithoutAThreadIsReported(t *testing.T) {
	a := testAdapter(t, map[string]channelConfig{"tg": {ChatID: "-100"}})
	a.clients["|"] = NewTelegram("http://unused", "gw-token")
	if _, opErr := a.execute(context.Background(), &channelclient.Op{
		Kind: "delete-conversation", Channel: "tg", Conversation: "conv-1",
	}); opErr == "" {
		t.Fatal("a delete-conversation with no thread id must be reported, not silently ignored")
	}
}

// The opt-in: this surface would rather lose the thread than accumulate one
// archived topic per conversation forever.
func TestDeleteConversationDeletesTheTopicWhenOptedIn(t *testing.T) {
	var calls []string
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, strings.TrimPrefix(r.URL.Path, "/telegram/call/"))
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer tg.Close()

	a := testAdapter(t, map[string]channelConfig{
		"tg": {ChatID: "-100", DeleteTopicOnConversationDelete: true},
	})
	a.clients["|"] = NewTelegram(tg.URL, "gw-token")

	tid := "42"
	msg := channelclient.Message{Kind: channelclient.MsgNotice, Body: "gone"}
	if _, opErr := a.execute(context.Background(), &channelclient.Op{
		Kind: "delete-conversation", Channel: "tg", Conversation: "conv-1",
		ThreadID: &tid, Message: &msg,
	}); opErr != "" {
		t.Fatalf("delete-conversation: %s", opErr)
	}
	// The topic is deleted, then ONE note goes to the general surface — see
	// TestDeletingTheTopicLeavesATraceOnTheGeneralSurface for why.
	if len(calls) != 2 || calls[0] != "deleteForumTopic" || calls[1] != "sendMessage" {
		t.Fatalf("want deleteForumTopic then the general-surface note, got %v", calls)
	}
	// Deleting REPLACES the tombstone: the topic is never marked and archived.
	for _, c := range calls {
		if c == "reopenForumTopic" || c == "closeForumTopic" {
			t.Fatalf("an opted-in surface must not mark and archive: %v", calls)
		}
	}
}

// A missing can_delete_messages is REPORTED, never softened into
// mark-and-archive — otherwise the setting means "delete it, or maybe not".
func TestDeleteTopicFailureIsReportedNotSoftened(t *testing.T) {
	var calls []string
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, strings.TrimPrefix(r.URL.Path, "/telegram/call/"))
		_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: not enough rights to delete the topic"}`))
	}))
	defer tg.Close()

	a := testAdapter(t, map[string]channelConfig{
		"tg": {ChatID: "-100", DeleteTopicOnConversationDelete: true},
	})
	a.clients["|"] = NewTelegram(tg.URL, "gw-token")

	tid := "42"
	_, opErr := a.execute(context.Background(), &channelclient.Op{
		Kind: "delete-conversation", Channel: "tg", Conversation: "conv-1", ThreadID: &tid,
	})
	if opErr == "" {
		t.Fatal("a refused deleteForumTopic must be reported as an op failure")
	}
	if !strings.Contains(opErr, "rights") {
		t.Fatalf("the reason must survive: %q", opErr)
	}
	if len(calls) != 1 {
		t.Fatalf("it must not fall back to archiving: %v", calls)
	}
}

// Two surfaces, one adapter, different answers — which is why the setting is on
// the CHANNEL and not on the ChannelAdapter.
func TestEachSurfaceFollowsItsOwnConfig(t *testing.T) {
	var calls []string
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, strings.TrimPrefix(r.URL.Path, "/telegram/call/"))
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	defer tg.Close()

	a := testAdapter(t, map[string]channelConfig{
		"keeps":   {ChatID: "-100"},
		"deletes": {ChatID: "-101", DeleteTopicOnConversationDelete: true},
	})
	a.clients["|"] = NewTelegram(tg.URL, "gw-token")

	tid := "42"
	msg := channelclient.Message{Kind: channelclient.MsgNotice, Body: "gone"}
	op := func(ch string) *channelclient.Op {
		return &channelclient.Op{Kind: "delete-conversation", Channel: ch, Conversation: "c", ThreadID: &tid, Message: &msg}
	}
	a.execute(context.Background(), op("keeps"))
	keepCalls := len(calls)
	if keepCalls != 3 {
		t.Fatalf("the default surface must mark and archive (3 calls), got %v", calls)
	}
	a.execute(context.Background(), op("deletes"))
	got := calls[keepCalls:]
	if len(got) != 2 || got[0] != "deleteForumTopic" || got[1] != "sendMessage" {
		t.Fatalf("the opted-in surface must delete and leave a note: %v", got)
	}
}

// A Channel's config must reach the adapter without a pod restart.
//
// refreshChannels used to run once at startup, and again only when an op named
// a channel the adapter had never seen — so editing an EXISTING channel's
// config changed nothing until the pod cycled. Found live: enabling
// deleteTopicOnConversationDelete on a running surface did nothing at all.
func TestServedChannelConfigIsRefreshed(t *testing.T) {
	cfg := `{"chatId":"-100"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/channel/channels" {
			_, _ = w.Write([]byte(`[{"name":"tg","config":` + cfg + `}]`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	a := &adapter{
		mgr: channelclient.NewManager(srv.URL, "t"), channelType: "telegram",
		fallbackGatewayURL: "http://gateway.test", fallbackGatewayToken: "gw-token",
		channels: map[string]servedChannel{}, reported: map[string]string{},
	}
	a.refreshChannels(context.Background())
	if sc, _ := a.channel("tg"); sc.cfg.DeleteTopicOnConversationDelete {
		t.Fatal("flag should start off")
	}

	// the operator edits the Channel; no pod restarts
	cfg = `{"chatId":"-100","deleteTopicOnConversationDelete":true}`
	a.refreshChannels(context.Background())
	sc, ok := a.channel("tg")
	if !ok || !sc.cfg.DeleteTopicOnConversationDelete {
		t.Fatal("a config edit must reach the adapter on the next refresh, not on the next restart")
	}
}

// Deleting the topic destroys the only place the conversation was visible, and
// its CR is gone too — so without a line on the GENERAL surface a thread simply
// vanishes and nothing says agent-ops did it.
func TestDeletingTheTopicLeavesATraceOnTheGeneralSurface(t *testing.T) {
	var calls []string
	var bodies []string
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, strings.TrimPrefix(r.URL.Path, "/telegram/call/"))
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer tg.Close()

	a := testAdapter(t, map[string]channelConfig{
		"tg": {ChatID: "-100", DeleteTopicOnConversationDelete: true},
	})
	a.clients["|"] = NewTelegram(tg.URL, "gw-token")

	tid := "42"
	if _, opErr := a.execute(context.Background(), &channelclient.Op{
		Kind: "delete-conversation", Channel: "tg", Conversation: "alert-abc123", ThreadID: &tid,
	}); opErr != "" {
		t.Fatalf("delete-conversation: %s", opErr)
	}
	if len(calls) != 2 || calls[0] != "deleteForumTopic" || calls[1] != "sendMessage" {
		t.Fatalf("want deleteForumTopic then sendMessage, got %v", calls)
	}
	note := bodies[1]
	if !strings.Contains(note, "alert-abc123") {
		t.Errorf("the note must name the conversation, since the topic that carried it is gone: %s", note)
	}
	// on the GENERAL surface: no thread id, or it would land in a topic that
	// no longer exists
	if strings.Contains(note, "message_thread_id") {
		t.Errorf("the note must go to the general surface, not a thread: %s", note)
	}
}
