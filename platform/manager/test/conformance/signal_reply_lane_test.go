//go:build conformance

package conformance

import (
	"encoding/json"
	"testing"
	"time"
)

// The addressed-reply lane (design D-d/D-i, channel-output-only): the one
// surface no shipped adapter can fully exercise end to end as a black box,
// since a poster never learns a drop reason over POST /signal/inbound's
// response (fire-and-forget, replysignal.go's own doc comment) — the real
// manager's own rules are pinned with the real implementation at
// internal/httpapi/replysignal_test.go. What belongs here is twofold:
//
//  1. signals/telegram, the one shipped adapter that carries a reply,
//     proven against the ONE boundary it actually observes — GET
//     /signal/threads (TestSignalTelegramReplyLaneConformance below).
//  2. This fake's own fidelity to the contract's validation table
//     (fakemanager_replylane.go), which every reply-carrying adapter
//     scenario depends on — pinned directly here so a regression in the
//     fake is caught where it is introduced, not wherever it is next
//     exercised by an adapter binary.

// postSignalDirect posts one signal batch straight to the fake manager
// under test, authenticated with the master token — the same request shape
// any signal adapter would send, used here without a binary in front of it
// because what is under test is the FAKE's own reply-lane validation
// (fakemanager_replylane.go's evaluateReplyLocked), not an adapter's.
func postSignalDirect(t *testing.T, mgr *FakeManager, source string, signals []map[string]any) (int, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"source": source, "signals": signals})
	return postJSON(t, mgr.URL()+"/signal/inbound", body, map[string]string{"Authorization": "Bearer " + mgr.Token})
}

// replySignal builds one addressed chat signal's wire shape.
func replySignal(conversationID, initiationID, channel, payload string) map[string]any {
	return map[string]any{
		"initiationId": initiationID, "conversationId": conversationID, "kind": "chat", "payload": payload,
		"labels": map[string]string{"agentops.dev/channel": channel},
	}
}

func waitForReplyDrop(t *testing.T, mgr *FakeManager, conversationID string) ReplyDrop {
	t.Helper()
	var found ReplyDrop
	waitFor(t, "a reply drop for "+conversationID, 5*time.Second, func() bool {
		for _, d := range mgr.ReplyDrops() {
			if d.ConversationID == conversationID {
				found = d
				return true
			}
		}
		return false
	})
	return found
}

// ---- 8.2: the four-step validation table, one test per reason --------------

func TestReplyLaneDropsConversationUnknown(t *testing.T) {
	mgr := NewFakeManager(t, "adapter-token")
	code, resp := postSignalDirect(t, mgr, "reply-unknown-src", []map[string]any{
		replySignal("no-such-conversation", "init-1", "ops", "hello"),
	})
	if code != 200 {
		t.Fatalf("a drop is still accepted at the transport level: %d %s", code, resp)
	}
	drop := waitForReplyDrop(t, mgr, "no-such-conversation")
	if drop.Reason != ReplyDropConversationUnknown {
		t.Fatalf("want %s, got %+v", ReplyDropConversationUnknown, drop)
	}
}

func TestReplyLaneDropsCorrelationMismatch(t *testing.T) {
	mgr := NewFakeManager(t, "adapter-token")
	mgr.SetConversation("reply-mismatch-conv", "id-mismatch",
		map[string]any{"channelRefs": []any{map[string]any{"name": "ops"}}, "correlationId": "the-real-correlation"},
		map[string]any{"phase": "Idle"})

	postSignalDirect(t, mgr, "reply-mismatch-src", []map[string]any{
		replySignal("id-mismatch", "a-different-initiationid", "ops", "hello"),
	})
	drop := waitForReplyDrop(t, mgr, "id-mismatch")
	if drop.Reason != ReplyDropCorrelationMismatch {
		t.Fatalf("want %s, got %+v", ReplyDropCorrelationMismatch, drop)
	}
	if got := mgr.ConvInputs("reply-mismatch-conv"); len(got) != 0 {
		t.Fatalf("a mismatched reply must append nothing, got %v", got)
	}
}

func TestReplyLaneDropsConversationClosed(t *testing.T) {
	mgr := NewFakeManager(t, "adapter-token")
	mgr.SetConversation("reply-closed-conv", "id-closed",
		map[string]any{"channelRefs": []any{map[string]any{"name": "ops"}}, "correlationId": "closed-correlation"},
		map[string]any{"phase": "Closed"})

	postSignalDirect(t, mgr, "reply-closed-src", []map[string]any{
		replySignal("id-closed", "closed-correlation", "ops", "still there?"),
	})
	drop := waitForReplyDrop(t, mgr, "id-closed")
	if drop.Reason != ReplyDropConversationClosed {
		t.Fatalf("want %s, got %+v", ReplyDropConversationClosed, drop)
	}
	if got := mgr.ConvInputs("reply-closed-conv"); len(got) != 0 {
		t.Fatalf("a reply to a Closed conversation must append nothing, got %v", got)
	}
}

func TestReplyLaneDropsChannelNotBound(t *testing.T) {
	mgr := NewFakeManager(t, "adapter-token")
	mgr.SetConversation("reply-notbound-conv", "id-notbound",
		map[string]any{"channelRefs": []any{map[string]any{"name": "ops"}}, "correlationId": "notbound-correlation"},
		map[string]any{"phase": "Idle"})

	// the label names a channel the conversation holds NO binding on
	postSignalDirect(t, mgr, "reply-notbound-src", []map[string]any{
		replySignal("id-notbound", "notbound-correlation", "other-channel", "hello"),
	})
	drop := waitForReplyDrop(t, mgr, "id-notbound")
	if drop.Reason != ReplyDropChannelNotBound {
		t.Fatalf("want %s, got %+v", ReplyDropChannelNotBound, drop)
	}
}

// TestReplyLaneDropsSelfInput pins coordination-loop's guard on the reply
// lane, mirroring internal/httpapi/replysignal_test.go's own
// TestResolveReplyDropsSelfInput: a reply whose channel label names the
// conversation itself is dropped before the closed/bound checks ever run.
func TestReplyLaneDropsSelfInput(t *testing.T) {
	mgr := NewFakeManager(t, "adapter-token")
	mgr.SetConversation("reply-self-conv", "id-self",
		map[string]any{"correlationId": "self-correlation"}, map[string]any{"phase": "Idle"})

	postSignalDirect(t, mgr, "reply-self-src", []map[string]any{
		replySignal("id-self", "self-correlation", "reply-self-conv", "echo of myself"),
	})
	drop := waitForReplyDrop(t, mgr, "id-self")
	if drop.Reason != ReplyDropSelfInput {
		t.Fatalf("want %s, got %+v", ReplyDropSelfInput, drop)
	}
}

// ---- 8.2: a reply is exempt from cooldown -----------------------------------

// TestReplyLaneIsExemptFromCooldown: with the source's own cooldown window
// simulated open (SetCooldownBlocking), an UNADDRESSED signal from it is
// silently withheld while an ADDRESSED reply from the very same source
// lands regardless — demonstrably fails if the exemption were removed (an
// addressed reply would then be withheld exactly like the unaddressed one,
// and ConvInputs would stay empty).
func TestReplyLaneIsExemptFromCooldown(t *testing.T) {
	mgr := NewFakeManager(t, "adapter-token")
	mgr.SetConversation("reply-cooldown-conv", "id-cooldown",
		map[string]any{"channelRefs": []any{map[string]any{"name": "ops"}}, "correlationId": "cooldown-correlation"},
		map[string]any{"phase": "Idle"})
	mgr.SetCooldownBlocking("reply-cooldown-src", true)

	postSignalDirect(t, mgr, "reply-cooldown-src", []map[string]any{
		{"initiationId": "fresh-task", "kind": "chat", "payload": "a brand new ask",
			"labels": map[string]string{"agentops.dev/channel": "ops"}},
	})
	waitFor(t, "the unaddressed signal to be withheld by cooldown", 5*time.Second,
		func() bool { return mgr.CooldownDrops("reply-cooldown-src") >= 1 })

	postSignalDirect(t, mgr, "reply-cooldown-src", []map[string]any{
		replySignal("id-cooldown", "cooldown-correlation", "ops", "a reply, not a new ask"),
	})
	waitFor(t, "the addressed reply to land despite the open cooldown window", 5*time.Second,
		func() bool { return len(mgr.ConvInputs("reply-cooldown-conv")) == 1 })
	if got := mgr.ConvInputs("reply-cooldown-conv"); len(got) != 1 || got[0] != "a reply, not a new ask" {
		t.Fatalf("want the one reply landed verbatim, got %v", got)
	}
}

// ---- 8.2: echo exclusion by the agentops.dev/channel label ------------------

// TestReplyLaneExcludesOriginButReachesOtherBoundChannels mirrors
// internal/httpapi/replysignal_test.go's own
// TestAddressedReplyExcludesOriginButReachesOtherBoundChannels: a reply
// labelled one bound channel relays to every OTHER bound channel, and never
// back to the one it named.
func TestReplyLaneExcludesOriginButReachesOtherBoundChannels(t *testing.T) {
	mgr := NewFakeManager(t, "adapter-token")
	mgr.SetConversation("reply-echo-conv", "id-echo",
		map[string]any{"channelRefs": []any{
			map[string]any{"name": "origin-channel"}, map[string]any{"name": "other-channel"},
		}, "correlationId": "echo-correlation"},
		map[string]any{"phase": "Idle"})

	postSignalDirect(t, mgr, "reply-echo-src", []map[string]any{
		replySignal("id-echo", "echo-correlation", "origin-channel", "does anyone see this twice?"),
	})
	waitFor(t, "the reply to land", 5*time.Second, func() bool { return len(mgr.ConvInputs("reply-echo-conv")) == 1 })

	relayed := mgr.RelayedTo("reply-echo-conv")
	if len(relayed) != 1 || relayed[0] != "other-channel" {
		t.Fatalf("want the reply relayed to other-channel alone, never its own origin, got %v", relayed)
	}
}

// ---- 8.1/8.2: signals/telegram's own half of the reply lane ----------------

// TestSignalTelegramReplyLaneConformance drives the one shipped adapter that
// carries a reply, at the one boundary it actually observes: GET
// /signal/threads. A reply in an unknown topic posts nothing (design
// D-d(4)'s uniform "post nothing" outcome, which covers this adapter's own
// view of conversation_unknown/channel_not_bound alike, since it never
// posts without resolving the thread first); a reply in a known topic posts
// the addressed chat signal, carrying both ids and the origin channel label.
func TestSignalTelegramReplyLaneConformance(t *testing.T) {
	mgr := NewFakeManager(t, "adapter-token")
	mgr.ServeSources(SourceInfo{Name: "tg-chat-reply", Config: json.RawMessage(`{"chatId":"-1001234567890","channel":"telegram-ops"}`)})
	port := freePort(t)
	p := start(t, "signal-telegram", build(t, "signals/telegram"), contractEnv(mgr, "telegram", port))
	p.Port = port
	waitHealthy(t, p)
	waitFor(t, "the adapter to list its sources", 10*time.Second, func() bool { return mgr.Listed("signal", "telegram") > 0 })

	// Topic 42 (the fixture's own message_thread_id) is UNKNOWN to the fake
	// yet — GET /signal/threads answers 404, and the adapter must post
	// nothing rather than guess.
	before := attempts(mgr, "tg-chat-reply")
	code, resp := postJSON(t, p.URL()+"/updates", fixture(t, "telegram-update-topic.json"), nil)
	if code/100 != 2 {
		t.Fatalf("POST /updates: %d %s", code, resp)
	}
	time.Sleep(2 * time.Second)
	if got := attempts(mgr, "tg-chat-reply") - before; got != 0 {
		t.Fatalf("a reply to an unknown topic must post nothing, got %d attempt(s)", got)
	}

	// Once the thread is known, RE-DELIVERING the same update (this adapter
	// is a stateless webhook, not a long-poller with its own offset — a
	// retried delivery is the realistic trigger, not a magic re-resolve)
	// resolves and posts the addressed reply, carrying both ids and the
	// channel label the source's own config names.
	mgr.SetThread("telegram-ops", "42", "conv-uid-1", "corr-1")
	code, resp = postJSON(t, p.URL()+"/updates", fixture(t, "telegram-update-topic.json"), nil)
	if code/100 != 2 {
		t.Fatalf("POST /updates (redelivery): %d %s", code, resp)
	}
	waitFor(t, "the reply to be posted", 20*time.Second, func() bool { return len(accepted(mgr, "tg-chat-reply")) >= 1 })
	post := accepted(mgr, "tg-chat-reply")[0]
	assertNormalized(t, post, "tg-chat-reply")
	s := post.Signals[0]
	if s["kind"] != "chat" || s["conversationId"] != "conv-uid-1" || s["initiationId"] != "corr-1" {
		t.Fatalf("addressed reply signal shape: %v", s)
	}
	labels, _ := s["labels"].(map[string]any)
	if labels["agentops.dev/channel"] != "telegram-ops" {
		t.Fatalf("a reply must carry the origin channel label: %v", labels)
	}
}
