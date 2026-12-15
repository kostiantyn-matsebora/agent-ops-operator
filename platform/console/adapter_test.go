package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// The console is a channel adapter first. These tests drive it against a fake
// manager implementing the /channel/* contract, so the properties that matter
// — at-least-once tolerance, deterministic thread ids, and the no-relay-loop
// rule — are pinned without a cluster.

// fakeManager serves the slice of the contract the console consumes and
// records everything it was told.
type fakeManager struct {
	mu       sync.Mutex
	ops      []Op
	next     int
	done     []map[string]string
	// inbound records every chat signal posted to /signal/inbound — both an
	// origination and a reply travel this one path now (channel-output-only
	// retired /channel/inbound). Each entry carries the signal's own fields
	// PLUS "text" (an alias of "payload") and "sender"/"channel" (pulled out
	// of "labels"), so the many tests written against the old
	// /channel/inbound shape keep reading the same two names.
	inbound  []map[string]any
	channels []ChannelInfo
	server   *httptest.Server
	// failInbound refuses a signal whose payload is this text, so a test can
	// make ONE item of a batch fail while its neighbours succeed.
	failInbound map[string]bool
	// verbs records every /command/* call as "<verb>:<name>".
	verbs []string
	// failVerb refuses the verb for these conversation names.
	failVerb map[string]bool
	// commandUnavailable makes every /command/* route answer 503, as the real
	// manager does with COMMAND_TOKEN unset — a test opts in deliberately,
	// since the fake otherwise always has a command credential configured.
	commandUnavailable bool
	// reads records every CommandReadEntry the console reported, and
	// skipReads names CONVERSATIONS the fake answers `skipped` for — the
	// manager's monotonic rule, from the console's side of the wire.
	reads     []CommandReadEntry
	skipReads map[string]bool
	failRead  bool
	// vocabRevisions is consumed one entry per /channel/ops call (last entry
	// repeats), set as the X-Agentops-Vocabulary-Revision response header —
	// ADA-6, the only way an otherwise-idle adapter learns of a change.
	vocabRevisions []string
	sent           int // op frames written to the stream
	acked          []string
	ackedSet       map[string]bool
}

func (f *fakeManager) commandUnavailableNow() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.commandUnavailable
}

func (f *fakeManager) setVocabRevisions(revs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vocabRevisions = revs
}

func newFakeManager(t *testing.T, channels ...ChannelInfo) *fakeManager {
	t.Helper()
	f := &fakeManager{
		channels: channels, failInbound: map[string]bool{}, skipReads: map[string]bool{},
		ackedSet: map[string]bool{}, failVerb: map[string]bool{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /channel/ops/stream", f.serveStream)
	// The console's acknowledgement is its receipt of the op. It reports no done:
	// any call to /done is recorded, and a test asserts there is none.
	mux.HandleFunc("POST /channel/ops/{id}/ack", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.acked = append(f.acked, r.PathValue("id"))
		f.ackedSet[r.PathValue("id")] = true
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "consumed": true})
	})
	mux.HandleFunc("POST /channel/ops/{id}/done", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.done = append(f.done, map[string]string{"id": r.PathValue("id")})
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	// /signal/inbound serves BOTH origination (Originator.Start) and reply
	// (Originator.Reply) — the console's one write surface left after
	// channel-output-only, both through the SIGNAL identity.
	mux.HandleFunc("POST /signal/inbound", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Source  string           `json:"source"`
			Signals []map[string]any `json:"signals"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, s := range body.Signals {
			text, _ := s["payload"].(string)
			if f.failInbound[text] {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "signal refused"})
				return
			}
			rec := map[string]any{"source": body.Source, "text": text}
			for k, v := range s {
				rec[k] = v
			}
			if labels, ok := s["labels"].(map[string]any); ok {
				if v, ok := labels[labelChatSender]; ok {
					rec["sender"] = v
				}
				if v, ok := labels[labelChatChannel]; ok {
					rec["channel"] = v
				}
			}
			f.inbound = append(f.inbound, rec)
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"queued": len(body.Signals), "conversations": 1})
	})
	verb := func(kind string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if f.commandUnavailableNow() {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "command auth not configured"})
				return
			}
			name := r.PathValue("name")
			f.mu.Lock()
			fail := f.failVerb[name]
			if !fail {
				f.verbs = append(f.verbs, kind+":"+name)
			}
			f.mu.Unlock()
			if fail {
				writeJSON(w, http.StatusConflict, map[string]string{"error": kind + " refused for " + name})
				return
			}
			writeJSON(w, http.StatusAccepted, commandResponse{OK: true, InvocationID: "inv-" + name})
		}
	}
	mux.HandleFunc("POST /command/conversations/{name}/close", verb("close"))
	mux.HandleFunc("POST /command/conversations/{name}/reopen", verb("reopen"))
	mux.HandleFunc("POST /command/conversations/{name}/delete", verb("delete"))
	mux.HandleFunc("POST /command/conversations/{name}/reset-context", verb("reset-context"))
	mux.HandleFunc("GET /channel/channels", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		writeJSON(w, http.StatusOK, f.channels)
	})
	mux.HandleFunc("POST /channel/channels/{name}/status", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /command/conversations/read", func(w http.ResponseWriter, r *http.Request) {
		if f.commandUnavailableNow() {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "command auth not configured"})
			return
		}
		var body struct {
			Actor string             `json:"actor"`
			Reads []CommandReadEntry `json:"reads"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		if f.failRead {
			f.mu.Unlock()
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "read refused"})
			return
		}
		f.reads = append(f.reads, body.Reads...)
		out := make([]CommandReadOutcome, 0, len(body.Reads))
		for _, e := range body.Reads {
			o := CommandReadOutcome{Conversation: e.Conversation, Channel: e.Channel, Reader: e.Reader, Outcome: "marked"}
			if f.skipReads[e.Conversation] {
				o.Outcome, o.Reason = "skipped", "the watermark would not advance"
			}
			out = append(out, o)
		}
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"results": out})
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeManager) queue(ops ...Op) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops = append(f.ops, ops...)
}

// sentCount is how many op frames the stream has written.
func (f *fakeManager) sentCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sent
}

// dones is every /done call received: always none, for the console.
func (f *fakeManager) dones() []map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]string(nil), f.done...)
}

// acknowledged is the id of every op the console acknowledged, in order.
func (f *fakeManager) acknowledged() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.acked...)
}

// serveStream is the manager's /channel/ops/stream: every op queued so far that
// is not yet acknowledged, in order, then each new one, as an SSE event.
func (f *fakeManager) serveStream(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	revs := f.vocabRevisions
	f.mu.Unlock()
	if len(revs) > 0 {
		w.Header().Set(VocabularyRevisionHeader, revs[0])
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flusher := w.(http.Flusher)
	flusher.Flush()
	for i := 1; i < len(revs); i++ {
		fmt.Fprintf(w, "event: vocabulary\ndata: {\"revision\":%q}\n\n", revs[i])
	}
	flusher.Flush()
	next := 0
	f.mu.Lock()
	acknowledgedAtConnect := map[string]bool{}
	for id := range f.ackedSet {
		acknowledgedAtConnect[id] = true
	}
	f.mu.Unlock()
	for r.Context().Err() == nil {
		f.mu.Lock()
		var due []Op
		for ; next < len(f.ops); next++ {
			if !acknowledgedAtConnect[f.ops[next].ID] {
				due = append(due, f.ops[next])
			}
		}
		f.mu.Unlock()
		for _, op := range due {
			data, _ := json.Marshal(op)
			fmt.Fprintf(w, "event: op\nid: %s\ndata: %s\n\n", op.ID, data)
			flusher.Flush()
			f.mu.Lock()
			f.sent++
			f.mu.Unlock()
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *fakeManager) reported() []CommandReadEntry {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]CommandReadEntry, len(f.reads))
	copy(out, f.reads)
	return out
}

func (f *fakeManager) calledVerbs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.verbs))
	copy(out, f.verbs)
	return out
}

func (f *fakeManager) inbounds() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]map[string]any, len(f.inbound))
	copy(out, f.inbound)
	return out
}

// consoleUnderTest wires an adapter over a pre-populated cache.
func consoleUnderTest(t *testing.T, f *fakeManager, objs ...*Object) (*Adapter, *Transcripts, *Cache) {
	t.Helper()
	cache := staticCache(objs...)
	// the static cache never lists, so mark it synced for Run() — every kind
	// staticCache's own Cache was built over (ConfigurableKinds, matching
	// state.go), or WaitForSync would never see every kind accounted for.
	for _, k := range ConfigurableKinds {
		cache.replace(k, cache.List(k))
	}
	tr := NewTranscripts()
	a := NewAdapter(NewManager(f.server.URL, "token"), cache, tr, "console")
	// A command credential is projected by default, as the chart's
	// commandToken copy normally is — a test that wants the "unavailable"
	// path sets f.commandUnavailable AND clears this directly.
	a.commandToken = "cmd-token"
	return a, tr, cache
}

func runUntil(t *testing.T, a *Adapter, cond func() bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.Run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("adapter did not reach the expected state")
}

func TestEnsureTopicUsesTheThreadTheManagerAssignedAcknowledgesAndReportsNothingBack(t *testing.T) {
	f := newFakeManager(t, ChannelInfo{Name: "console"})
	a, tr, _ := consoleUnderTest(t, f)

	tid := "console-7f3c-uid"
	f.queue(Op{ID: "topic:task-abc:console", Channel: "console", Conversation: "task-abc", Kind: "ensure-topic", ThreadID: &tid, Topic: &TopicDescriptor{Conversation: "task-abc", Title: "t"}})
	runUntil(t, a, func() bool { return f.sentCount() == 1 })
	time.Sleep(50 * time.Millisecond)
	if got := f.acknowledged(); len(got) != 1 || got[0] != "topic:task-abc:console" {
		t.Fatalf("the console acknowledges the op it received, got %v", got)
	}
	if reports := f.dones(); len(reports) != 0 {
		t.Fatalf("the console reports no done, got %+v", reports)
	}
	_ = tr
}

func TestRedeliveredSendRendersOnce(t *testing.T) {
	f := newFakeManager(t, ChannelInfo{Name: "console"})
	a, tr, _ := consoleUnderTest(t, f)
	thread := "console-uid-1"
	send := Op{ID: "send:42", Channel: "console", Kind: "send", ThreadID: &thread, Message: &OpMessage{Kind: "answer", Body: "done"}}
	f.queue(send, send) // at-least-once: the manager may redeliver

	runUntil(t, a, func() bool { return f.sentCount() == 2 })
	time.Sleep(50 * time.Millisecond)
	if msgs := tr.Thread(thread); len(msgs) != 1 {
		t.Fatalf("redelivered op must render once, got %d: %+v", len(msgs), msgs)
	}
}

func TestRelayIsAttributedAndAcksAreDistinct(t *testing.T) {
	f := newFakeManager(t, ChannelInfo{Name: "console"})
	a, tr, _ := consoleUnderTest(t, f)
	thread := "console-uid-1"
	f.queue(
		Op{ID: "s1", Channel: "console", Kind: "send", ThreadID: &thread,
			Message: &OpMessage{Kind: "relay", Origin: "telegram", Sender: "kim", Body: "look at this"}},
		Op{ID: "s2", Channel: "console", Kind: "send", ThreadID: &thread, Message: &OpMessage{Kind: "notice", Body: "🔧 On it…"}},
		Op{ID: "s3", Channel: "console", Kind: "send", ThreadID: &thread, Message: &OpMessage{Kind: "answer", Body: "restarted the deployment"}},
	)
	runUntil(t, a, func() bool { return len(tr.Thread(thread)) == 3 })

	msgs := tr.Thread(thread)
	// The kind and the sender are FIELD READS now, not a prefix match against
	// Telegram HTML. The text keeps the attribution too, because the console
	// renders one string per bubble and the SPA shows it verbatim.
	if msgs[0].Kind != MsgRelay || msgs[0].Sender != "telegram/kim" ||
		!strings.Contains(msgs[0].Text, "look at this") {
		t.Fatalf("relay not attributed: %+v", msgs[0])
	}
	if msgs[1].Kind != MsgAck {
		t.Fatalf("ack not classified: %+v", msgs[1])
	}
	if msgs[2].Kind != MsgAgent {
		t.Fatalf("agent output should not be an ack: %+v", msgs[2])
	}
}

// The rule the console exists to not break: an op it RECEIVED is never posted
// back inbound. Only a human typing in the browser reaches /channel/inbound.
func TestNoRelayLoop(t *testing.T) {
	f := newFakeManager(t, ChannelInfo{Name: "console"})
	conv := obj("conversations", "conv", "1", `{"profileRef":{"name":"ops"}}`,
		`{"threads":[{"channel":"console","threadId":"console-uid-1"}]}`)
	a, tr, _ := consoleUnderTest(t, f, conv)
	thread := "console-uid-1"

	// the manager fans a console user's own message back as a relay
	f.queue(Op{ID: "s1", Channel: "console", Kind: "send", ThreadID: &thread,
		Message: &OpMessage{Kind: "relay", Origin: "console", Sender: "kim", Body: "restart it"}})
	runUntil(t, a, func() bool { return len(tr.Thread(thread)) == 1 })

	if got := f.inbounds(); len(got) != 0 {
		t.Fatalf("a received op was re-posted inbound: %+v", got)
	}
}

func TestSendMarksPendingThenConfirms(t *testing.T) {
	f := newFakeManager(t, ChannelInfo{Name: "console"})
	conv := obj("conversations", "conv", "1", `{"profileRef":{"name":"ops"},"correlationId":"corr-1"}`,
		`{"threads":[{"channel":"console","threadId":"console-uid-1"}]}`)
	a, tr, _ := consoleUnderTest(t, f, conv)
	// serve the channel list so PrimaryChannel resolves
	a.refreshChannels(context.Background())
	originator := NewOriginator(f.server.URL, "signal-token", "console")

	sendReq := SendRequest{
		Conversation: "conv", CorrelationID: "corr-1", ConversationID: "uid-conv",
		Sender: "kim", Reader: "kim", Text: "restart it",
	}
	if _, err := a.Send(context.Background(), originator, sendReq); err != nil {
		t.Fatal(err)
	}
	msgs := tr.Thread("console-uid-1")
	if len(msgs) != 1 || !msgs[0].Pending || msgs[0].Kind != MsgLocal {
		t.Fatalf("local message should be pending: %+v", msgs)
	}
	in := f.inbounds()
	if len(in) != 1 || in[0]["conversationId"] != "uid-conv" || in[0]["text"] != "restart it" || in[0]["sender"] != "kim" {
		t.Fatalf("inbound payload wrong: %+v", in)
	}

	// the manager's ack confirms it
	thread := "console-uid-1"
	f.queue(Op{ID: "ack1", Channel: "console", Kind: "send", ThreadID: &thread, Message: &OpMessage{Kind: "notice", Body: "🔧 On it…"}})
	runUntil(t, a, func() bool { return len(tr.Thread(thread)) == 2 })
	if tr.Thread(thread)[0].Pending {
		t.Fatal("ack must confirm the pending message")
	}
}

// A message typed HERE and the copy the manager delivers back are ONE message.
//
// The console receives its own users' messages now — it renders nothing it is
// not sent, so withholding them is what left a composer-started conversation
// with no question above its answer. The delivered copy CONFIRMS the bubble
// already on screen instead of becoming a second one, and it does so without
// comparing text to anything.
func TestOwnMessageDeliveredBackConfirmsInsteadOfDuplicating(t *testing.T) {
	f := newFakeManager(t, ChannelInfo{Name: "console"})
	conv := obj("conversations", "conv", "1", `{"profileRef":{"name":"ops"},"correlationId":"corr-1"}`,
		`{"threads":[{"channel":"console","threadId":"console-uid-1"}]}`)
	a, tr, _ := consoleUnderTest(t, f, conv)
	a.refreshChannels(context.Background())
	thread := "console-uid-1"
	originator := NewOriginator(f.server.URL, "signal-token", "console")

	sendReq := SendRequest{
		Conversation: "conv", CorrelationID: "corr-1", ConversationID: "uid-conv",
		Sender: "kim", Reader: "kim", Text: "restart it",
	}
	if _, err := a.Send(context.Background(), originator, sendReq); err != nil {
		t.Fatal(err)
	}
	// the manager delivers that same message back to this surface
	f.queue(Op{ID: "input:conv:in-9:console", Channel: "console", Kind: "send", ThreadID: &thread,
		Message: &OpMessage{Kind: "relay", Origin: "console", Sender: "kim", Body: "restart it"}})
	runUntil(t, a, func() bool { return !tr.Thread(thread)[0].Pending })

	msgs := tr.Thread(thread)
	if len(msgs) != 1 {
		t.Fatalf("one message typed, one message shown: %+v", msgs)
	}
	if msgs[0].Kind != MsgLocal || msgs[0].Sender != "kim" || msgs[0].Text != "restart it" {
		t.Fatalf("the reader's own words, attributed to them: %+v", msgs[0])
	}
	if msgs[0].recordID != "in-9" {
		t.Fatalf("the bubble must stand for the input it is, so a merge cannot double it: %+v", msgs[0])
	}
	if got := f.inbounds(); len(got) != 1 {
		t.Fatalf("the delivered copy must never be re-posted inbound: %+v", got)
	}
}

// A message from ANOTHER surface is somebody else's words, however it arrives.
func TestDeliveredMessageFromAnotherSurfaceStaysARelay(t *testing.T) {
	f := newFakeManager(t, ChannelInfo{Name: "console"})
	a, tr, _ := consoleUnderTest(t, f)
	thread := "console-uid-1"
	f.queue(Op{ID: "input:conv:in-3:console", Channel: "console", Kind: "send", ThreadID: &thread,
		Message: &OpMessage{Kind: "relay", Origin: "telegram", Sender: "kim", Body: "have a look"}})
	runUntil(t, a, func() bool { return len(tr.Thread(thread)) == 1 })

	msg := tr.Thread(thread)[0]
	if msg.Kind != MsgRelay || msg.Sender != "telegram/kim" {
		t.Fatalf("a remote sender keeps their attribution: %+v", msg)
	}
	if msg.recordID != "in-3" {
		t.Fatalf("a delivered message names the input it is: %+v", msg)
	}
}

func TestSendRefusedForObservedConversation(t *testing.T) {
	f := newFakeManager(t, ChannelInfo{Name: "console"})
	// bound to telegram only: no console thread, so nothing to reply into
	conv := obj("conversations", "conv", "1", `{"profileRef":{"name":"ops"},"correlationId":"corr-1"}`,
		`{"threads":[{"channel":"telegram","threadId":"55"}]}`)
	a, _, _ := consoleUnderTest(t, f, conv)
	a.refreshChannels(context.Background())
	originator := NewOriginator(f.server.URL, "signal-token", "console")

	sendReq := SendRequest{
		Conversation: "conv", CorrelationID: "corr-1", ConversationID: "uid-conv",
		Sender: "kim", Reader: "kim", Text: "hello",
	}
	if _, err := a.Send(context.Background(), originator, sendReq); !errors.Is(err, errNotJoined) {
		t.Fatalf("observed conversations must refuse sends, got %v", err)
	}
	if got := f.inbounds(); len(got) != 0 {
		t.Fatalf("nothing should have been posted: %+v", got)
	}
}

// The UI token is a per-channel credential resolved from the projected env,
// never read from a Secret through the API.
func TestUITokenComesFromProjectedChannelCredentials(t *testing.T) {
	prefix := "AGENTOPS_CRED_CONSOLE_"
	t.Setenv(prefix+"uiToken", "s3cret")
	f := newFakeManager(t, ChannelInfo{Name: "console", CredentialEnvPrefix: prefix})
	a, _, _ := consoleUnderTest(t, f)
	a.refreshChannels(context.Background())
	if got := a.UITokenFromChannel(); got != "s3cret" {
		t.Fatalf("uiToken not resolved from projected credentials: %q", got)
	}
}

// commandToken is projected the SAME way uiToken is — through the served
// Channel's own CredentialEnvPrefix, discovered by refreshChannels rather
// than fixed at construction, because the chart's copy can land after this
// pod starts.
func TestCommandTokenComesFromProjectedChannelCredentials(t *testing.T) {
	prefix := "AGENTOPS_CRED_CONSOLE_"
	t.Setenv(prefix+"commandToken", "cmd-s3cret")
	f := newFakeManager(t, ChannelInfo{Name: "console", CredentialEnvPrefix: prefix})
	cache := staticCache()
	for _, k := range ConfigurableKinds {
		cache.replace(k, cache.List(k))
	}
	a := NewAdapter(NewManager(f.server.URL, "token"), cache, NewTranscripts(), "console")
	// Unlike consoleUnderTest, start with NO command token so this test
	// proves refreshChannels is what adopts it, not the test harness default.
	a.commandToken = ""
	a.refreshChannels(context.Background())
	if got := a.CommandToken(); got != "cmd-s3cret" {
		t.Fatalf("commandToken not resolved from projected channel credentials: %q", got)
	}
}

func TestChannelNoticeWithoutThreadIsStillVisible(t *testing.T) {
	f := newFakeManager(t, ChannelInfo{Name: "console"})
	a, tr, _ := consoleUnderTest(t, f)
	f.queue(Op{ID: "n1", Channel: "console", Kind: "send", Message: &OpMessage{Kind: "notice", Body: "🤖 **Agents**: /ops"}})
	runUntil(t, a, func() bool { return len(tr.Thread("channel:console")) == 1 })
	if msg := tr.Thread("channel:console")[0]; !strings.Contains(msg.Text, "Agents") {
		t.Fatalf("channel-level notice lost: %+v", msg)
	}
}

// The browser token is projected into this pod at creation. Reading it must not
// wait on the manager's channel listing — the console once served the WRONG
// AUTH MODE for a full minute on a fresh install because it did.
func TestProjectedCredentialsAreReadFromTheEnvironment(t *testing.T) {
	t.Setenv("AGENTOPS_CRED_CONSOLE_uiToken", "tok-from-env")
	t.Setenv("AGENTOPS_CRED_CONSOLE_readerSalt", "salt-from-env")
	t.Setenv("AGENTOPS_CRED_CONSOLE_commandToken", "cmd-from-env")

	a := NewAdapter(nil, nil, nil, "console")
	a.adoptProjectedCredentials()

	a.mu.Lock()
	tok, salt, cmd := a.uiToken, a.readerSalt, a.commandToken
	a.mu.Unlock()
	if tok != "tok-from-env" {
		t.Fatalf("token not adopted from the environment: %q", tok)
	}
	if salt != "salt-from-env" {
		t.Fatalf("reader salt not adopted from the environment: %q", salt)
	}
	if cmd != "cmd-from-env" {
		t.Fatalf("command token not adopted from the environment: %q", cmd)
	}
	if !a.CommandAvailable() {
		t.Fatal("a console holding a projected commandToken must report commands available")
	}
}

// Absent the chart's commandToken projection, the console must say so rather
// than erroring on first use (task 6.4) — CommandAvailable is the one place
// every caller checks before reaching /command/*.
func TestCommandUnavailableWithNoProjectedToken(t *testing.T) {
	a := NewAdapter(nil, nil, nil, "console")
	if a.CommandAvailable() {
		t.Fatal("a fresh adapter with no projected commandToken must report commands unavailable")
	}
}

// Only the contract's own prefix, and only its two keys.
func TestProjectedCredentialsIgnoreUnrelatedEnvironment(t *testing.T) {
	t.Setenv("SOMETHING_uiToken", "not-ours")
	t.Setenv("AGENTOPS_CRED_CONSOLE_botToken", "another-key")

	a := NewAdapter(nil, nil, nil, "console")
	a.adoptProjectedCredentials()

	a.mu.Lock()
	tok := a.uiToken
	a.mu.Unlock()
	if tok != "" {
		t.Fatalf("adopted a credential it should not recognise: %q", tok)
	}
}

// A listing that has not arrived is a STARTUP race, and its retry is not the
// steady refresh interval. Serving no channel must be retried in about a second.
func TestBootstrapRetryIsFasterThanTheRefreshInterval(t *testing.T) {
	if channelBootstrapInterval >= channelRefreshInterval {
		t.Fatalf("bootstrap retry %v is not faster than the refresh interval %v",
			channelBootstrapInterval, channelRefreshInterval)
	}
	if channelBootstrapInterval > 5*time.Second {
		t.Fatalf("bootstrap retry %v is long enough for a browser to meet the wrong auth mode",
			channelBootstrapInterval)
	}

	a := NewAdapter(nil, nil, nil, "console")
	if a.hasChannels() {
		t.Fatal("a fresh adapter reports channels it has not resolved")
	}
	a.mu.Lock()
	a.channels["console"] = consoleChannelConfig{}
	a.mu.Unlock()
	if !a.hasChannels() {
		t.Fatal("a resolved channel is not reported")
	}
}
