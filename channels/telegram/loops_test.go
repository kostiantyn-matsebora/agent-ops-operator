package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/channelclient"
)

// This file closes the coverage gaps the ops/send dispatcher refactor left
// behind (main.go's execute() split into executeEnsureTopic/executeSend/etc,
// channelclient.Manager moved out to lib/channelclient): opsLoop and
// refreshLoop themselves had never been invoked by any test (every other test
// drives pollOnce/refreshChannels directly, which is why the loops around
// them sat at 0%), and reopenPreviousTopic/tombstoneAndArchive had only ever
// been driven down their happy paths.

// ---- opsLoop ----------------------------------------------------------

// TestOpsLoopDeliversAnOpThenStopsOnCancellation runs the real opsLoop
// against a fake manager and a fake Bot API gateway: one op is offered, and
// the loop must read it, acknowledge it, deliver it to Telegram and report it
// done -- all without the test ever calling pollOnce directly. Once that
// delivery is observed the test cancels the loop's context and opsLoop must
// return instead of continuing to poll.
func TestOpsLoopDeliversAnOpThenStopsOnCancellation(t *testing.T) {
	tid := "42"
	op := channelclient.Op{ID: "close-1", Channel: "tg", Kind: "close-topic", ThreadID: &tid}

	var mu sync.Mutex
	served := false
	doneCh := make(chan struct{}, 1)

	mgrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/channel/channels":
			// opsLoop's own first call: refreshChannels() runs before the poll
			// loop starts, and this is the ONE channel it must resolve, falling
			// back to TELEGRAM_GATEWAY_URL/TOKEN since no credential is projected.
			_, _ = w.Write([]byte(`[{"name":"tg","config":{"chatId":"-100"}}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/channel/ops":
			mu.Lock()
			already := served
			served = true
			mu.Unlock()
			if already {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			_ = json.NewEncoder(w).Encode(op)
		case strings.HasSuffix(r.URL.Path, "/ack"):
			_, _ = w.Write([]byte(`{"ok":true,"deliveryTtlSeconds":60}`))
		case strings.HasSuffix(r.URL.Path, "/done"):
			w.WriteHeader(http.StatusNoContent)
			select {
			case doneCh <- struct{}{}:
			default:
			}
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer mgrSrv.Close()

	var bot []string
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bot = append(bot, strings.TrimPrefix(r.URL.Path, "/telegram/call/"))
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer tgSrv.Close()

	a := &adapter{
		mgr: channelclient.NewManager(mgrSrv.URL, "tok"), channelType: "telegram",
		fallbackGatewayURL: tgSrv.URL, fallbackGatewayToken: "gw",
		pace: newPacer(), completed: newCompletedOps(16),
		channels: map[string]servedChannel{}, reported: map[string]string{},
		clients: map[string]*Telegram{},
	}

	ctx, cancel := context.WithCancel(context.Background())
	loopDone := make(chan struct{})
	go func() {
		a.opsLoop(ctx)
		close(loopDone)
	}()

	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("opsLoop never delivered and reported the op")
	}
	cancel()

	select {
	case <-loopDone:
	case <-time.After(2 * time.Second):
		t.Fatal("opsLoop did not stop once its context was cancelled")
	}

	if len(bot) == 0 || bot[0] != "closeForumTopic" {
		t.Fatalf("the Bot API was not called as expected by the delivered op: %v", bot)
	}
}

// ---- refreshLoop --------------------------------------------------------

// TestRefreshLoopStopsAtOnceWithNoTickElapsed pins the guard every iteration
// of refreshLoop opens with: a context already past its deadline when the
// loop starts must make it return without ever touching the manager, rather
// than spinning through a 60s sleep first.
func TestRefreshLoopStopsAtOnceWithNoTickElapsed(t *testing.T) {
	called := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/channel/channels" {
			select {
			case called <- struct{}{}:
			default:
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	a := &adapter{
		mgr: channelclient.NewManager(srv.URL, "t"), channelType: "telegram",
		channels: map[string]servedChannel{}, reported: map[string]string{},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already done before the loop ever runs

	loopDone := make(chan struct{})
	go func() {
		a.refreshLoop(ctx)
		close(loopDone)
	}()

	select {
	case <-loopDone:
	case <-time.After(2 * time.Second):
		t.Fatal("refreshLoop must return at once against an already-cancelled context")
	}
	select {
	case <-called:
		t.Fatal("refreshLoop must not refresh channels once its context has ended")
	default:
	}
}

// TestRefreshLoopRefreshesChannelsOnATimer waits out the loop's real 60s
// timer -- refreshLoop has no injectable interval (unlike reportAttempts/
// reportPause), so this is the only way to exercise the branch that actually
// calls refreshChannels rather than only the cancellation guard around it.
// Found live: a Channel edit (deleteTopicOnConversationDelete) reached a
// running adapter only after this loop's tick, never before it.
func TestRefreshLoopRefreshesChannelsOnATimer(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out refreshLoop's real 60s timer; skipped under -short")
	}
	called := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/channel/channels" {
			select {
			case called <- struct{}{}:
			default:
			}
			_, _ = w.Write([]byte(`[]`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	a := &adapter{
		mgr: channelclient.NewManager(srv.URL, "t"), channelType: "telegram",
		channels: map[string]servedChannel{}, reported: map[string]string{},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.refreshLoop(ctx)

	select {
	case <-called:
		// refreshChannels ran once the 60s tick fired.
	case <-time.After(70 * time.Second):
		t.Fatal("refreshLoop never refreshed channels within 70s of starting")
	}
}

// ---- reopenPreviousTopic --------------------------------------------------

// A PreviousThreadID that is not a number cannot be un-archived at all --
// falling back to a fresh topic (rather than failing the op) is deliberate,
// because the hint is advisory, never load-bearing.
func TestReopenPreviousTopicFallsBackOnAnInvalidThreadID(t *testing.T) {
	var calls []string
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, strings.TrimPrefix(r.URL.Path, "/telegram/call/"))
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1,"message_thread_id":99}}`))
	}))
	defer tg.Close()

	a := testAdapter(t, map[string]channelConfig{"tg": {ChatID: "-100"}})
	a.clients["|"] = NewTelegram(tg.URL, "gw-token")

	op := &channelclient.Op{Channel: "tg", Kind: "ensure-topic", Topic: &channelclient.TopicDescriptor{
		Conversation: "conv-1", PreviousThreadID: "not-a-number",
	}}
	threadID, opErr := a.execute(context.Background(), op)
	if opErr != "" {
		t.Fatalf("execute: %s", opErr)
	}
	if threadID != "99" {
		t.Fatalf("threadID = %q, want a fresh topic (99), since the hint could not be parsed", threadID)
	}
	if len(calls) != 1 || calls[0] != "createForumTopic" {
		t.Fatalf("want a fresh createForumTopic only, got %v", calls)
	}
}

// Telegram refusing to un-archive (deleted by hand, say) must fall through to
// creating a fresh topic rather than stranding the op -- the manager has
// already moved the conversation back to Idle expecting a thread to answer in.
func TestReopenPreviousTopicFallsBackWhenReopenFails(t *testing.T) {
	var calls []string
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := strings.TrimPrefix(r.URL.Path, "/telegram/call/")
		calls = append(calls, method)
		if method == "reopenForumTopic" {
			_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: TOPIC_DELETED"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1,"message_thread_id":101}}`))
	}))
	defer tg.Close()

	a := testAdapter(t, map[string]channelConfig{"tg": {ChatID: "-100"}})
	a.clients["|"] = NewTelegram(tg.URL, "gw-token")

	op := &channelclient.Op{Channel: "tg", Kind: "ensure-topic", Topic: &channelclient.TopicDescriptor{
		Conversation: "conv-1", PreviousThreadID: "77",
	}}
	threadID, opErr := a.execute(context.Background(), op)
	if opErr != "" {
		t.Fatalf("execute: %s", opErr)
	}
	if threadID != "101" {
		t.Fatalf("threadID = %q, want the freshly created topic (101)", threadID)
	}
	if len(calls) != 2 || calls[0] != "reopenForumTopic" || calls[1] != "createForumTopic" {
		t.Fatalf("want reopenForumTopic then a fresh createForumTopic, got %v", calls)
	}
}

// ---- tombstoneAndArchive --------------------------------------------------

// Un-archiving the topic is the first call a tombstone needs -- if it fails,
// nothing was posted and the op must simply be reported as failed (never
// retried into a mark-and-archive that never happened).
func TestTombstoneAndArchiveReportsAFailedReopen(t *testing.T) {
	var calls []string
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, strings.TrimPrefix(r.URL.Path, "/telegram/call/"))
		_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: TOPIC_DELETED"}`))
	}))
	defer tg.Close()

	a := testAdapter(t, map[string]channelConfig{"tg": {ChatID: "-100"}})
	a.clients["|"] = NewTelegram(tg.URL, "gw-token")

	tid := "42"
	msg := channelclient.Message{Kind: channelclient.MsgNotice, Body: "gone"}
	_, opErr := a.execute(context.Background(), &channelclient.Op{
		Kind: "delete-conversation", Channel: "tg", Conversation: "conv-1",
		ThreadID: &tid, Message: &msg,
	})
	if opErr == "" {
		t.Fatal("a failed reopen must be reported, not silently treated as success")
	}
	if len(calls) != 1 || calls[0] != "reopenForumTopic" {
		t.Fatalf("want only the failed reopenForumTopic call, got %v", calls)
	}
}

// A post that fails mid-tombstone must still close the topic -- a topic left
// open after a failed tombstone is worse than a missing tombstone -- and the
// op is reported failed, never silently swallowed.
//
// sendMessage is called TWICE here, never once: SendWith's own General-surface
// fallback retries the same post with no message_thread_id the first time a
// topic-scoped send fails, so a fake server failing it unconditionally sees
// both attempts before tombstoneAndArchive gives up and closes the topic.
func TestTombstoneAndArchiveClosesTheTopicWhenPostingFails(t *testing.T) {
	var calls []string
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := strings.TrimPrefix(r.URL.Path, "/telegram/call/")
		calls = append(calls, method)
		if method == "sendMessage" {
			_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: chat not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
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
	if opErr == "" {
		t.Fatal("a failed post mid-tombstone must be reported as an op failure")
	}
	want := []string{"reopenForumTopic", "sendMessage", "sendMessage", "closeForumTopic"}
	if len(calls) != len(want) {
		t.Fatalf("want %v, got %v", want, calls)
	}
	for i, c := range want {
		if calls[i] != c {
			t.Fatalf("call %d: want %s, got %s (all: %v)", i, c, calls[i], calls)
		}
	}
}
