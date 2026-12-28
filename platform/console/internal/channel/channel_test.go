package channel_test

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

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/channel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/channel/trigger"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	conversations "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

// fakeManager offers a script of ops on every stream connection, minus the ones
// already acknowledged — which is what the real manager does — and records every
// call the adapter makes.
type fakeManager struct {
	mu       sync.Mutex
	script   []string // op JSON, in order
	acked    map[string]int
	failAck  map[string]int // op id -> how many acks to refuse with 500
	requests []string
	vocab    string
}

func newFakeManager(ops ...string) *fakeManager {
	return &fakeManager{script: ops, acked: map[string]int{}, failAck: map[string]int{}}
}

func (f *fakeManager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path)
	f.mu.Unlock()
	switch {
	case r.URL.Path == "/channel/ops/stream":
		f.stream(w, r)
	case strings.HasSuffix(r.URL.Path, "/ack"):
		f.ack(w, r)
	case r.URL.Path == "/channel/channels":
		_, _ = w.Write([]byte(`[]`))
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeManager) stream(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	if f.vocab != "" {
		w.Header().Set("X-Agentops-Vocabulary-Revision", f.vocab)
	}
	w.WriteHeader(http.StatusOK)
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, raw := range f.script {
		var op struct{ ID string }
		_ = json.Unmarshal([]byte(raw), &op)
		if f.acked[op.ID] > 0 {
			continue
		}
		fmt.Fprintf(w, "event: op\nid: %s\ndata: %s\n\n", op.ID, raw)
	}
}

func (f *fakeManager) ack(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/channel/ops/"), "/ack")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAck[id] > 0 {
		f.failAck[id]--
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	f.acked[id]++
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeManager) ackedCount(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.acked[id]
}

func (f *fakeManager) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

type fakeReceiver struct {
	mu    sync.Mutex
	ops   []conversations.Op
	vocab []string
	err   error
}

func (r *fakeReceiver) ReceiveOp(_ context.Context, op conversations.Op) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ops = append(r.ops, op)
	return r.err
}

func (r *fakeReceiver) NoteVocabularyRevision(rev string) {
	r.mu.Lock()
	r.vocab = append(r.vocab, rev)
	r.mu.Unlock()
}

func (r *fakeReceiver) received() []conversations.Op {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]conversations.Op(nil), r.ops...)
}

var tuneOnce sync.Once

func run(t *testing.T, f *fakeManager, recv conversations.OpReceiver, done func() bool) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	tuneOnce.Do(func() {
		// Once for the whole binary: a previous test's refresh loop may still be
		// unwinding, and rewriting these per test would race with its read.
		trigger.StreamBackoffInitial, trigger.StreamBackoffMax = 5*time.Millisecond, 10*time.Millisecond
		trigger.ChannelRefreshInterval, trigger.ChannelBootstrapInterval = time.Hour, time.Hour
	})
	cfg := &core.Config{ManagerURL: srv.URL, AdapterToken: "t", AdapterName: "console"}
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() { defer close(finished); channel.New(cfg, core.NewSettings(cfg), recv).Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for !done() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	// let any stray second delivery arrive before judging
	time.Sleep(60 * time.Millisecond)
	cancel()
	<-finished
}

var allKinds = []string{
	`{"id":"op-1","channel":"console","kind":"ensure-topic","threadId":"console-u1","conversation":"c1"}`,
	`{"id":"op-2","channel":"console","kind":"send","threadId":"console-u1","message":{"kind":"answer","body":"hello","choices":[{"label":"Yes","command":"/yes"}]}}`,
	`{"id":"op-3","channel":"console","kind":"close-topic","threadId":"console-u1"}`,
	`{"id":"op-4","channel":"console","kind":"delete-conversation","threadId":"console-u1","message":{"kind":"notice","body":"gone"}}`,
	`{"id":"op-5","channel":"console","kind":"send","message":{"kind":"notice","body":"no thread"}}`,
}

func TestEveryOpKindIsHandedOverAndAcknowledgedOnce(t *testing.T) {
	f := newFakeManager(allKinds...)
	recv := &fakeReceiver{}
	run(t, f, recv, func() bool { return f.ackedCount("op-5") > 0 })

	got := recv.received()
	if len(got) != 5 {
		t.Fatalf("handed over %d ops, want 5", len(got))
	}
	wantKinds := []string{"ensure-topic", "send", "close-topic", "delete-conversation", "send"}
	for i, op := range got {
		if op.Kind != wantKinds[i] || op.ID != fmt.Sprintf("op-%d", i+1) {
			t.Errorf("op %d = %+v", i, op)
		}
		if n := f.ackedCount(op.ID); n != 1 {
			t.Errorf("op %s acknowledged %d times, want 1", op.ID, n)
		}
	}
	if m := got[1].Message; m == nil || m.Body != "hello" || len(m.Choices) != 1 || m.Choices[0].Command != "/yes" {
		t.Errorf("the structured message did not survive the hand-over: %+v", got[1].Message)
	}
	if got[4].ThreadID != nil {
		t.Errorf("a thread-less op gained a thread: %v", *got[4].ThreadID)
	}
}

func TestTheChannelSideWritesNothingButTheAcknowledgement(t *testing.T) {
	f := newFakeManager(allKinds...)
	run(t, f, &fakeReceiver{}, func() bool { return f.ackedCount("op-5") > 0 })
	for _, call := range f.calls() {
		switch {
		case strings.HasPrefix(call, "GET "):
		case strings.HasPrefix(call, "POST /channel/ops/") && strings.HasSuffix(call, "/ack"):
		default:
			t.Errorf("unexpected call %q: the channel side may only read and acknowledge", call)
		}
		if strings.Contains(call, "/channel/inbound") || strings.HasSuffix(call, "/done") || strings.Contains(call, "/signal/") {
			t.Errorf("forbidden call %q", call)
		}
	}
}

// A failed acknowledgement drops the connection and the manager offers the op
// again. The module must see it once; the acknowledgement is retried until it
// lands, then never repeated.
func TestAReOfferedOpIsHandedOverOnceAndAcknowledgedOnce(t *testing.T) {
	f := newFakeManager(allKinds[1])
	f.failAck["op-2"] = 2
	recv := &fakeReceiver{}
	run(t, f, recv, func() bool { return f.ackedCount("op-2") > 0 })

	if n := len(recv.received()); n != 1 {
		t.Fatalf("a re-offered op was handed over %d times, want 1", n)
	}
	if n := f.ackedCount("op-2"); n != 1 {
		t.Fatalf("acknowledged %d times, want 1", n)
	}
}

// An op the module cannot apply is still acknowledged: the manager keeps nothing
// to redeliver, and a replay would fail the same way.
func TestAnOpTheModuleRefusesIsStillAcknowledged(t *testing.T) {
	f := newFakeManager(allKinds[0])
	recv := &fakeReceiver{err: errors.New("ensure-topic carries no thread id")}
	run(t, f, recv, func() bool { return f.ackedCount("op-1") > 0 })
	if f.ackedCount("op-1") != 1 {
		t.Fatal("a refused op was not acknowledged")
	}
}

func TestTheVocabularyRevisionReachesTheModule(t *testing.T) {
	f := newFakeManager(allKinds[0])
	f.vocab = "rev-9"
	recv := &fakeReceiver{}
	run(t, f, recv, func() bool { return f.ackedCount("op-1") > 0 })
	recv.mu.Lock()
	defer recv.mu.Unlock()
	if len(recv.vocab) == 0 || recv.vocab[0] != "rev-9" {
		t.Fatalf("vocabulary revisions = %v", recv.vocab)
	}
}
