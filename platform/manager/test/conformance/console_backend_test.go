//go:build conformance

package conformance

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The console backend is ONE process playing a channel adapter and a signal
// adapter (console-modular-architecture, design D13). Its channel set runs in
// TestConsoleConformance and its signal set in TestSignalConsoleConformance;
// the tests below pin the four obligations that only bite because both roles
// share one process. The binary is the real one, never a stub.

const (
	consoleBackendDir = "platform/console/cmd/backend"
	consoleUIToken    = "ui-secret"
	// consoleCorrelation is deliberately unlike the conversation's name and
	// ID, so a reply that derives an id instead of propagating it cannot pass.
	consoleCorrelation = "corr-7f3a-verbatim"
)

// consoleBackend is a running console backend bound to a fake manager.
type consoleBackend struct {
	mgr *FakeManager
	p   *Process
}

// startConsoleBackend runs the real backend against a fake manager that serves
// the console channel and one joined conversation, c1 (id uid-c1).
func startConsoleBackend(t *testing.T) *consoleBackend {
	t.Helper()
	mgr := NewFakeManager(t, "adapter-token")
	api := NewFakeAPIServer(t)
	bindConsoleConversation(mgr, "c1", "uid-c1", consoleCorrelation)
	mgr.ServeChannels(ChannelInfo{Name: "console",
		Config:              json.RawMessage(`{"authEnabled":true,"writeEnabled":true,"signalSource":"console"}`),
		CredentialEnvPrefix: "AGENTOPS_CRED_CONSOLE_"})
	port := freePort(t)
	env := append(contractEnv(mgr, "console", port), api.Env()...)
	// The fake's signal auth checks only the master token, so the signal
	// identity is the master token — a modelling simplification.
	env = append(env, "SIGNAL_ADAPTER_TOKEN="+mgr.Token, "UI_DIR="+t.TempDir(), "AGENTOPS_CRED_CONSOLE_uiToken="+consoleUIToken)
	p := start(t, "console-backend", build(t, consoleBackendDir), env)
	p.Port = port
	waitHealthy(t, p)
	waitFor(t, "the console to list its channels", 15*time.Second, func() bool { return mgr.Listed("channel", "console") > 0 })
	return &consoleBackend{mgr: mgr, p: p}
}

// bindConsoleConversation seeds a conversation with a console thread. An empty
// correlation models one that predates correlation ids.
func bindConsoleConversation(mgr *FakeManager, name, id, correlation string) {
	spec := map[string]any{"channelRefs": []any{map[string]any{"name": "console"}}}
	if correlation != "" {
		spec["correlationId"] = correlation
	}
	mgr.SetConversation(name, id, spec, map[string]any{"phase": "Idle",
		"threads": []any{map[string]any{"channel": "console", "threadId": "console-" + id}}})
}

func (c *consoleBackend) post(t *testing.T, path, body string) (int, string) {
	t.Helper()
	return postJSON(t, c.p.URL()+path, []byte(body), map[string]string{"Authorization": "Bearer " + consoleUIToken})
}

// reply types text into conversation name, retrying while the console's cache
// has not yet seen the conversation (404), and returns the final status.
func (c *consoleBackend) reply(t *testing.T, name, text string) int {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"text": text})
	var code int
	waitFor(t, "the console to know conversation "+name, 15*time.Second, func() bool {
		code, _ = c.post(t, "/api/conversations/"+name+"/messages", string(body))
		return code != http.StatusNotFound
	})
	return code
}

// queueConsoleOps queues n ops of differing kinds for the console, returning their ids.
func queueConsoleOps(mgr *FakeManager) []string {
	ops := []map[string]any{
		{"id": "op-topic", "channel": "console", "conversation": "c1", "kind": "ensure-topic", "threadId": "console-uid-c1",
			"correlationId": consoleCorrelation, "topic": map[string]any{"conversation": "c1", "title": "t", "kind": "alert"}},
		{"id": "op-answer", "channel": "console", "conversation": "c1", "kind": "send", "threadId": "console-uid-c1",
			"correlationId": consoleCorrelation, "message": map[string]any{"kind": "answer", "body": "the answer body", "status": "succeeded"}},
		{"id": "op-notice", "channel": "console", "conversation": "c1", "kind": "send", "threadId": "console-uid-c1",
			"correlationId": consoleCorrelation, "message": map[string]any{"kind": "notice", "body": "a notice body"}},
	}
	ids := make([]string, 0, len(ops))
	for _, op := range ops {
		mgr.QueueOp(op)
		ids = append(ids, op["id"].(string))
	}
	return ids
}

func waitAcked(t *testing.T, mgr *FakeManager, ids []string) {
	t.Helper()
	waitFor(t, "every op to be acknowledged", 20*time.Second, func() bool {
		got := map[string]bool{}
		for _, id := range mgr.Acks() {
			got[id] = true
		}
		for _, id := range ids {
			if !got[id] {
				return false
			}
		}
		return true
	})
}

// quiet is how long the suite watches for a signal that must NOT arrive.
const quiet = 1500 * time.Millisecond

// ADA-5: nothing the channel side renders comes back as a signal.
func TestConsoleBackendNeverReingestsARenderedOpAsASignal(t *testing.T) {
	c := startConsoleBackend(t)
	waitAcked(t, c.mgr, queueConsoleOps(c.mgr))
	time.Sleep(quiet)
	if posts := c.mgr.SignalPosts(); len(posts) != 0 {
		t.Fatalf("rendering ops must post no signal, the console posted %d: %v", len(posts), posts)
	}
}

// ADA-5, the typed-message side: the one signal the console posts carries the
// person's text, never the body of an op it rendered.
func TestConsoleBackendPostsOnlyWhatAPersonTypedAfterRenderingOps(t *testing.T) {
	c := startConsoleBackend(t)
	waitAcked(t, c.mgr, queueConsoleOps(c.mgr))
	if code := c.reply(t, "c1", "typed by a person"); code/100 != 2 {
		t.Fatalf("an authenticated reply must be accepted, got %d", code)
	}
	waitFor(t, "the typed signal", 10*time.Second, func() bool { return len(accepted(c.mgr, "console")) >= 1 })
	time.Sleep(quiet)
	posts := accepted(c.mgr, "console")
	if len(posts) != 1 || len(posts[0].Signals) != 1 || posts[0].Signals[0]["payload"] != "typed by a person" {
		t.Fatalf("exactly the typed message must be posted, got %v", posts)
	}
}

// ADA-14, ADP-2: the reply propagates the conversation's correlation id
// verbatim as initiationId and addresses it by its system ID.
func TestConsoleBackendReplyPropagatesTheCorrelationIDVerbatim(t *testing.T) {
	c := startConsoleBackend(t)
	if code := c.reply(t, "c1", "hello"); code/100 != 2 {
		t.Fatalf("reply refused: %d", code)
	}
	waitFor(t, "the reply signal", 10*time.Second, func() bool { return len(accepted(c.mgr, "console")) >= 1 })
	s := accepted(c.mgr, "console")[0].Signals[0]
	if s["initiationId"] != consoleCorrelation {
		t.Fatalf("initiationId must be the conversation's correlationId verbatim (%q), got %v", consoleCorrelation, s["initiationId"])
	}
	if s["conversationId"] != "uid-c1" {
		t.Fatalf("conversationId must be the conversation's own ID, got %v", s["conversationId"])
	}
}

// ADA-14: the console never mints a correlation id for a conversation that has
// none; it refuses the reply and posts nothing.
func TestConsoleBackendNeverMintsACorrelationIDForAReply(t *testing.T) {
	c := startConsoleBackend(t)
	bindConsoleConversation(c.mgr, "c-old", "uid-old", "")
	code := c.reply(t, "c-old", "hello")
	if code/100 == 2 {
		t.Fatalf("a reply to a conversation with no correlation id must be refused, got %d", code)
	}
	time.Sleep(quiet)
	if posts := c.mgr.SignalPosts(); len(posts) != 0 {
		t.Fatalf("no signal may be posted, and no id minted, for it: %v", posts)
	}
}

// ADP-3: the console holds the state to dedup, cool down or group, and does
// none of it. The manager's cooldown is open for its source throughout.
func TestConsoleBackendAppliesNoDedupCooldownOrGrouping(t *testing.T) {
	c := startConsoleBackend(t)
	c.mgr.SetCooldownBlocking("console", true)
	const n = 3
	for i := 0; i < n; i++ {
		if code, body := c.post(t, "/api/conversations/start", `{"task":"identical task"}`); code/100 != 2 {
			t.Fatalf("start %d refused: %d %s", i, code, body)
		}
		if code := c.reply(t, "c1", "identical reply"); code/100 != 2 {
			t.Fatalf("reply %d refused: %d", i, code)
		}
	}
	waitFor(t, "every message to reach the manager", 15*time.Second, func() bool { return len(accepted(c.mgr, "console")) >= 2*n })
	var starts, replies []map[string]any
	for _, p := range accepted(c.mgr, "console") {
		for _, s := range p.Signals {
			if _, addressed := s["conversationId"]; addressed {
				replies = append(replies, s)
			} else {
				starts = append(starts, s)
			}
		}
	}
	if len(starts) != n || len(replies) != n {
		t.Fatalf("every identical message must be posted: %d starts, %d replies, want %d each", len(starts), len(replies), n)
	}
	assertDistinct(t, starts, "initiationId", "each start is its own aggregation unit")
	assertDistinct(t, replies, "signalId", "each reply is a distinct message")
}

func assertDistinct(t *testing.T, signals []map[string]any, field, why string) {
	t.Helper()
	seen := map[any]bool{}
	for _, s := range signals {
		v := s[field]
		if v == nil || v == "" || seen[v] {
			t.Fatalf("%s must differ across messages (%s): %v", field, why, signals)
		}
		seen[v] = true
	}
}

// Receipt-only acknowledgement: each op is acknowledged on receipt, exactly
// once, and /done is never called.
func TestConsoleBackendAcknowledgesOnReceiptAndNeverCallsDone(t *testing.T) {
	c := startConsoleBackend(t)
	ids := queueConsoleOps(c.mgr)
	waitAcked(t, c.mgr, ids)
	time.Sleep(quiet)
	counts := map[string]int{}
	for _, id := range c.mgr.Acks() {
		counts[id]++
	}
	for _, id := range ids {
		if counts[id] != 1 {
			t.Fatalf("op %s must be acknowledged exactly once, got %d (%v)", id, counts[id], c.mgr.Acks())
		}
	}
	if done := c.mgr.DoneCalls(); len(done) != 0 {
		t.Fatalf("the receipt-only console must call no /done, called it for %s", strings.Join(done, ", "))
	}
}

// ---- the signal set -----------------------------------------------------

// TestSignalConsoleConformance is the signal set against the console backend:
// a person's typed message posts as a normalized chat signal, bearer-authed,
// naming its source, with a signalId stable across a re-send and a start and a
// reply each shaped as the contract says.
func TestSignalConsoleConformance(t *testing.T) {
	c := startConsoleBackend(t)
	// A start: unaddressed, its own initiationId, labelled for the console channel.
	if code, body := c.post(t, "/api/conversations/start", `{"task":"investigate the disk"}`); code/100 != 2 {
		t.Fatalf("start refused: %d %s", code, body)
	}
	waitFor(t, "the start", 10*time.Second, func() bool { return len(accepted(c.mgr, "console")) >= 1 })
	start := accepted(c.mgr, "console")[0]
	if !start.Bearer || start.Source != "console" || len(start.Signals) != 1 {
		t.Fatalf("a start must be one bearer-authed signal naming its source: %+v", start)
	}
	s := start.Signals[0]
	if id, _ := s["initiationId"].(string); id == "" {
		t.Fatalf("a start needs an initiationId: %v", s)
	}
	if s["kind"] != "chat" || s["payload"] != "investigate the disk" || s["conversationId"] != nil {
		t.Fatalf("a start is an unaddressed chat signal carrying the task: %v", s)
	}
	if labels, _ := s["labels"].(map[string]any); labels["agentops.dev/channel"] != "console" {
		t.Fatalf("every chat signal carries the channel label: %v", s)
	}
	// A reply: addressed, with a signalId of its own.
	if code := c.reply(t, "c1", "and the memory?"); code/100 != 2 {
		t.Fatalf("reply refused: %d", code)
	}
	waitFor(t, "the reply", 10*time.Second, func() bool { return len(accepted(c.mgr, "console")) >= 2 })
	reply := accepted(c.mgr, "console")[1]
	assertNormalized(t, reply, "console")
	if c.mgr.Unauthorized() != 0 {
		t.Fatalf("%d unauthenticated requests", c.mgr.Unauthorized())
	}
}

// ADP-9: a shipped adapter sends a signalId on EVERY signal. A start is a
// signal too, and each distinct start is a distinct message.
func TestSignalConsoleStartCarriesASignalIDDistinctPerMessage(t *testing.T) {
	c := startConsoleBackend(t)
	for _, task := range []string{"first task", "second task"} {
		if code, body := c.post(t, "/api/conversations/start", `{"task":"`+task+`"}`); code/100 != 2 {
			t.Fatalf("start refused: %d %s", code, body)
		}
	}
	waitFor(t, "both starts", 10*time.Second, func() bool { return len(accepted(c.mgr, "console")) >= 2 })
	posts := accepted(c.mgr, "console")
	signalIDsOf(t, posts[0])
	assertDifferentMessageHasDifferentSignalIDs(t, posts[0], posts[1])
}

// ADP-9, the reply side: each typed reply has a signalId of its own.
func TestSignalConsoleReplyCarriesASignalIDDistinctPerMessage(t *testing.T) {
	c := startConsoleBackend(t)
	for _, text := range []string{"one", "two"} {
		if code := c.reply(t, "c1", text); code/100 != 2 {
			t.Fatalf("reply refused: %d", code)
		}
	}
	waitFor(t, "both replies", 10*time.Second, func() bool { return len(accepted(c.mgr, "console")) >= 2 })
	posts := accepted(c.mgr, "console")
	signalIDsOf(t, posts[0])
	assertDifferentMessageHasDifferentSignalIDs(t, posts[0], posts[1])
}
