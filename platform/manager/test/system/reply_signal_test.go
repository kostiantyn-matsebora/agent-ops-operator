//go:build system

package system

// channel-output-only tasks.md 10.1-10.2 — the reply-as-signal lane (design
// D-i/D-e), driven through the real gateway-telegram -> signals/telegram ->
// GET /signal/threads -> POST /signal/inbound chain against the real fake
// Bot API, in a real cluster. envtest/conformance already pin the pure
// routing decisions (resolveReply's four steps); what only a real cluster
// adds is the SAME lane reached through signals/telegram's own real HTTP
// client and the manager's real chart-rendered Service, not an in-process
// call.
//
// Every helper these two lanes need (waitThreadOn, botCallsOnThread,
// postCommandClose, waitTaskSettled) is reused from async_e2e_test.go /
// commandsurface_test.go, same package, never redefined.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// telegramReplyUpdate builds the fake Bot API's own Update shape for a topic
// reply — the same literal shape TestAsyncInboundChatThroughTelegramFakeAndConsole
// (async_e2e_test.go, 9.5) already uses, factored out so 10.1 and 10.2 do not
// hand-duplicate it a third time.
func telegramReplyUpdate(messageID int, threadID int64, text string) []byte {
	update := map[string]any{
		"update_id": time.Now().Unix() % 1_000_000_000,
		"message": map[string]any{
			"message_id": messageID, "date": time.Now().Unix(),
			"from": map[string]any{"id": 1234567890, "is_bot": false, "first_name": "Operator"},
			"chat": map[string]any{"id": -1001234567890, "title": "ops", "type": "supergroup", "is_forum": true},
			"text": text, "is_topic_message": true, "message_thread_id": threadID,
		},
	}
	raw, _ := json.Marshal(update)
	return raw
}

// conversationsWithCorrelationID counts live conversations carrying this
// correlationId — the shared proof both 10.1 and 10.2 need that a reply
// never opens a successor (conversation-identity: "a lookup by correlationId
// would skip a Closed one and open a new conversation under the same id",
// the exact silent outcome design D-e forbids, and D-i's own addressing-by-id
// rule is what keeps an OPEN reply from doing the same).
func conversationsWithCorrelationID(t *testing.T, ctx context.Context, e *Env, correlationID string) int {
	t.Helper()
	items, err := e.K.Conversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range items {
		if c.Spec.CorrelationID == correlationID {
			n++
		}
	}
	return n
}

// ---- 10.1 -------------------------------------------------------------

// 10.1 A reply to an OPEN conversation, through signals/telegram against the
// real fake Bot API: it joins the conversation as a new input — a second run
// on the SAME name/ID — and opens no second conversation for the same
// correlationId.
func TestReplySignalThroughTelegramJoinsOpenConversation(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())

	fp := "e2e-reply-open-tg-" + stamp
	e.PostTask(t, SourceFanout, fp, "echo "+fp)
	conv := e.ConversationFor(t, fp, 2*time.Minute)
	conv = e.WaitRun(t, conv.Name, 1, 3*time.Minute)
	correlationID := conv.Spec.CorrelationID
	firstRunCount := len(conv.Status.Runs)

	thread := waitThreadOn(t, ctx, e, conv.Name, ChannelTelegram, 2*time.Minute)
	threadInt, err := strconv.ParseInt(thread, 10, 64)
	if err != nil {
		t.Fatalf("telegram thread id %q is not numeric: %v", thread, err)
	}

	// The stub runtime answers "[stub] <input minus its directive word>".
	followUp := "reply-open-" + stamp
	e.BotFeed(t, telegramReplyUpdate(9101, threadInt, "echo "+followUp))

	// Joins as a new run on the conversation this thread already names —
	// never a successor.
	conv2 := e.WaitRun(t, conv.Name, firstRunCount+1, 3*time.Minute)
	if conv2.Spec.CorrelationID != correlationID {
		t.Fatalf("the reply must continue the SAME correlationId, got %q want %q", conv2.Spec.CorrelationID, correlationID)
	}
	if conv2.Name != conv.Name {
		t.Fatalf("the reply must continue the SAME conversation name, got %q want %q", conv2.Name, conv.Name)
	}

	if n := conversationsWithCorrelationID(t, ctx, e, correlationID); n != 1 {
		t.Fatalf("a reply to an OPEN conversation must never open a successor: %d conversations now carry correlationId %q", n, correlationID)
	}

	waitFor(t, "the telegram reply answered on the same thread", 3*time.Minute, func() (bool, error) {
		for _, c := range botCallsOnThread(t, e, "sendMessage", thread) {
			b, _ := json.Marshal(c["body"])
			if strings.Contains(string(b), "[stub] "+followUp) {
				return true, nil
			}
		}
		return false, nil
	})
}

// ---- 10.2 -------------------------------------------------------------

// 10.2 A reply to a CLOSED conversation, through signals/telegram against
// the real fake Bot API: design D-e's notice reaches the SAME thread, the
// conversation stays Closed, no new run starts, and no successor opens for
// the same correlationId.
func TestReplySignalToClosedConversationNoticesAndStaysClosed(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())

	fp := "e2e-reply-closed-tg-" + stamp
	e.PostTask(t, SourceFanout, fp, "echo "+fp)
	conv := e.ConversationFor(t, fp, 2*time.Minute)
	conv = e.WaitRun(t, conv.Name, 1, 3*time.Minute)
	correlationID := conv.Spec.CorrelationID
	runsBeforeClose := len(conv.Status.Runs)

	thread := waitThreadOn(t, ctx, e, conv.Name, ChannelTelegram, 2*time.Minute)
	threadInt, err := strconv.ParseInt(thread, 10, 64)
	if err != nil {
		t.Fatalf("telegram thread id %q is not numeric: %v", thread, err)
	}

	closeCode, closeAccepted := postCommandClose(t, e, conv.Name)
	if closeCode != 202 || len(closeAccepted.TaskIDs) != 1 {
		t.Fatalf("closing the conversation: %d %+v", closeCode, closeAccepted)
	}
	auth := bearerPrefix + e.Values.AdapterToken
	waitTaskSettled(t, e, auth, closeAccepted.TaskIDs[0], 2*time.Minute)
	waitFor(t, "the conversation closed", 2*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, conv.Name)
		return err == nil && c.Status.Phase == agentopsv1alpha1.ConversationClosed, err
	})

	before := len(botCallsOnThread(t, e, "sendMessage", thread))
	e.BotFeed(t, telegramReplyUpdate(9102, threadInt, "echo closed-reply-"+stamp))

	// design D-e: dropped as conversation_closed, told on the SAME thread,
	// naming where to reopen (ClosedConversationNotice's own fixed text,
	// internal/chat/router.go) — never a new run, never a reopen.
	waitFor(t, "the closed-conversation notice reaches the same telegram thread", 2*time.Minute, func() (bool, error) {
		calls := botCallsOnThread(t, e, "sendMessage", thread)
		if len(calls) <= before {
			return false, nil
		}
		for _, c := range calls[before:] {
			b, _ := json.Marshal(c["body"])
			if strings.Contains(string(b), "This conversation is closed") {
				return true, nil
			}
		}
		return false, nil
	})

	final, err := e.K.Conversation(ctx, conv.Name)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("a reply to a closed conversation must never reopen it, got %q", final.Status.Phase)
	}
	if len(final.Status.Runs) != runsBeforeClose {
		t.Fatalf("a reply to a closed conversation must start no new run, had %d now has %d", runsBeforeClose, len(final.Status.Runs))
	}
	if n := conversationsWithCorrelationID(t, ctx, e, correlationID); n != 1 {
		t.Fatalf("a reply to a closed conversation must never open a successor: %d conversations now carry correlationId %q", n, correlationID)
	}
}
