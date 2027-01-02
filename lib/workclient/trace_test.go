package workclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

// newTestSender starts a TraceSender against srv (or no server at all, when
// srv is nil) with a manually-driven tick channel -- a test fires a flush by
// sending on tick, never by sleeping on a real clock.
func newTestSender(t *testing.T, srv *httptest.Server) (*TraceSender, chan time.Time) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	url := "http://unused.invalid"
	if srv != nil {
		url = srv.URL
		t.Cleanup(srv.Close)
	}
	control := &Control{BaseURL: url, Convo: "convo-abc12", HTTP: &http.Client{Timeout: 5 * time.Second}}
	tick := make(chan time.Time)
	return NewTraceSender(ctx, control, tick), tick
}

// waitForBatch blocks on received with a deadline instead of sleeping, per
// go.md's "no time.Sleep to wait -- wait on a condition with a deadline."
func waitForBatch(t *testing.T, received chan TraceBatch) TraceBatch {
	t.Helper()
	select {
	case b := <-received:
		return b
	case <-time.After(2 * time.Second):
		t.Fatal("no batch reached the server before the deadline")
		return TraceBatch{}
	}
}

// waitForCondition polls cond on a short interval until it is true or a
// deadline passes -- a condition with a deadline, never a sleep, for a fact
// (a counter, a map entry) the sender's own background goroutine sets
// asynchronously after a flush.
func waitForCondition(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for !cond() {
		select {
		case <-deadline:
			t.Fatal("condition not met before the deadline")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func newRecordingServer(t *testing.T, status func(TraceBatch) int) (*httptest.Server, chan TraceBatch) {
	t.Helper()
	received := make(chan TraceBatch, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b TraceBatch
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Errorf("decode batch: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(status(b))
		received <- b
	}))
	return srv, received
}

func TestTraceSenderEmitNeverBlocksOnAFullBuffer(t *testing.T) {
	sender, _ := newTestSender(t, nil) // no server: nothing is ever flushed, so the buffer only grows.
	sender.BeginRun("r-full")

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < maxBufferedTraceEvents+50; i++ {
			sender.Emit(TraceEvent{Kind: TraceKindText, Text: "x"})
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Emit blocked instead of dropping once the buffer filled")
	}

	sender.mu.Lock()
	n := len(sender.pending)
	sender.mu.Unlock()
	if n != maxBufferedTraceEvents {
		t.Errorf("pending = %d, want the buffer capped at %d (newest events dropped past it)", n, maxBufferedTraceEvents)
	}
}

func TestTraceSenderDropsABatchOnPostFailure(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	sender, tick := newTestSender(t, srv)
	sender.BeginRun("r-1")
	sender.Emit(TraceEvent{Kind: TraceKindText, Text: "hello"})

	tick <- time.Now()
	waitForCondition(t, func() bool { return atomic.LoadInt32(&hits) == 1 })
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Errorf("server hits = %d, want exactly 1 -- a dropped batch must not be retried", got)
	}

	// The run is unaffected: Emit still accepts events and a later flush
	// still tries to send them (it is not permanently disabled, unlike 404).
	sender.Emit(TraceEvent{Kind: TraceKindText, Text: "still going"})
	tick <- time.Now()
	waitForCondition(t, func() bool { return atomic.LoadInt32(&hits) == 2 })
}

func TestTraceSender404StopsOnlyThatRun(t *testing.T) {
	srv, received := newRecordingServer(t, func(b TraceBatch) int {
		if len(b.Events) > 0 && b.Events[0].RunID == "r-gone" {
			return http.StatusNotFound
		}
		return http.StatusOK
	})
	sender, tick := newTestSender(t, srv)

	sender.BeginRun("r-gone")
	sender.Emit(TraceEvent{Kind: TraceKindText, Text: "first"})
	tick <- time.Now()
	waitForBatch(t, received)

	// The sender's own goroutine sets stopped["r-gone"] AFTER the response
	// to the flush above -- wait on that fact itself, not a sleep, before
	// proving a further Emit for the same run id is now a no-op.
	waitForCondition(t, func() bool {
		sender.mu.Lock()
		defer sender.mu.Unlock()
		return sender.stopped["r-gone"]
	})
	sender.Emit(TraceEvent{Kind: TraceKindText, Text: "after the 404, still r-gone"})
	sender.BeginRun("r-ok")
	sender.Emit(TraceEvent{Kind: TraceKindText, Text: "a different run"})
	tick <- time.Now()
	b := waitForBatch(t, received)

	for _, ev := range b.Events {
		if ev.RunID == "r-gone" {
			t.Errorf("r-gone kept sending after its 404: %+v", ev)
		}
	}
	var sawOK bool
	for _, ev := range b.Events {
		if ev.RunID == "r-ok" {
			sawOK = true
		}
	}
	if !sawOK {
		t.Error("r-ok's own event never reached the server")
	}
}

func TestTraceSenderEmitFillsConvoRunIDAndIncreasingSeq(t *testing.T) {
	srv, received := newRecordingServer(t, func(TraceBatch) int { return http.StatusOK })
	sender, tick := newTestSender(t, srv)
	sender.BeginRun("r-seq")
	sender.Emit(TraceEvent{Kind: TraceKindText, Text: "one"})
	sender.Emit(TraceEvent{Kind: TraceKindText, Text: "two"})
	tick <- time.Now()
	b := waitForBatch(t, received)

	if len(b.Events) != 2 {
		t.Fatalf("events = %d, want 2", len(b.Events))
	}
	for i, ev := range b.Events {
		if ev.Convo != "convo-abc12" {
			t.Errorf("event %d: convo = %q, want convo-abc12", i, ev.Convo)
		}
		if ev.RunID != "r-seq" {
			t.Errorf("event %d: runId = %q, want r-seq", i, ev.RunID)
		}
	}
	if b.Events[0].Seq != 1 || b.Events[1].Seq != 2 {
		t.Errorf("seq = %d, %d, want 1, 2 in order", b.Events[0].Seq, b.Events[1].Seq)
	}
}

func TestTraceSenderTruncatesArgumentsAndOutput(t *testing.T) {
	srv, received := newRecordingServer(t, func(TraceBatch) int { return http.StatusOK })
	sender, tick := newTestSender(t, srv)
	sender.BeginRun("r-trunc")
	sender.Emit(TraceEvent{Kind: TraceKindToolStart, ToolCallID: "c1", Tool: "Bash", Arguments: strings.Repeat("a", MaxTraceArgumentsBytes+100)})
	sender.Emit(TraceEvent{Kind: TraceKindToolEnd, ToolCallID: "c1", Output: strings.Repeat("o", MaxTraceOutputBytes+100)})
	tick <- time.Now()
	b := waitForBatch(t, received)

	if len(b.Events) != 2 {
		t.Fatalf("events = %d, want 2", len(b.Events))
	}
	start, end := b.Events[0], b.Events[1]
	if len(start.Arguments) != MaxTraceArgumentsBytes || !start.Truncated {
		t.Errorf("arguments: len=%d truncated=%v, want len=%d truncated=true", len(start.Arguments), start.Truncated, MaxTraceArgumentsBytes)
	}
	if len(end.Output) != MaxTraceOutputBytes || !end.Truncated {
		t.Errorf("output: len=%d truncated=%v, want len=%d truncated=true", len(end.Output), end.Truncated, MaxTraceOutputBytes)
	}
}

func TestTraceSenderEndRunDropsItsOwnUnflushedEvents(t *testing.T) {
	sender, _ := newTestSender(t, nil)
	sender.BeginRun("r-ended")
	sender.Emit(TraceEvent{Kind: TraceKindText, Text: "never sent"})
	sender.EndRun()

	sender.mu.Lock()
	n := len(sender.pending)
	sender.mu.Unlock()
	if n != 0 {
		t.Errorf("pending = %d after EndRun, want 0", n)
	}

	// Emit after EndRun, before any BeginRun, is a no-op -- nothing to flush.
	sender.Emit(TraceEvent{Kind: TraceKindText, Text: "no active run"})
	sender.mu.Lock()
	n = len(sender.pending)
	sender.mu.Unlock()
	if n != 0 {
		t.Errorf("pending = %d after an Emit with no active run, want 0", n)
	}
}

func TestTraceSenderBeginRunRestartsSeqPerRun(t *testing.T) {
	srv, received := newRecordingServer(t, func(TraceBatch) int { return http.StatusOK })
	sender, tick := newTestSender(t, srv)

	sender.BeginRun("r-one")
	sender.Emit(TraceEvent{Kind: TraceKindText, Text: "a"})
	sender.Emit(TraceEvent{Kind: TraceKindText, Text: "b"})
	tick <- time.Now()
	waitForBatch(t, received)

	sender.BeginRun("r-two")
	sender.Emit(TraceEvent{Kind: TraceKindText, Text: "c"})
	tick <- time.Now()
	b := waitForBatch(t, received)

	if len(b.Events) != 1 || b.Events[0].Seq != 1 {
		t.Errorf("r-two's first event: %+v, want exactly one event with seq=1", b.Events)
	}
}

func TestTraceSenderEndRunWithNoActiveRunIsANoOp(t *testing.T) {
	sender, _ := newTestSender(t, nil)
	sender.EndRun() // never began a run -- must not panic or touch anything.
	sender.mu.Lock()
	n := len(sender.pending)
	sender.mu.Unlock()
	if n != 0 {
		t.Errorf("pending = %d, want 0", n)
	}
}

func TestTraceSenderEndRunOnlyDropsTheEndingRunsOwnEvents(t *testing.T) {
	srv, received := newRecordingServer(t, func(TraceBatch) int { return http.StatusOK })
	sender, tick := newTestSender(t, srv)

	sender.BeginRun("r-a")
	sender.Emit(TraceEvent{Kind: TraceKindText, Text: "a"})
	sender.BeginRun("r-b") // no EndRun("r-a") first -- r-a's event is still pending.
	sender.Emit(TraceEvent{Kind: TraceKindText, Text: "b"})
	sender.EndRun() // ends r-b: must drop r-b's own event but keep r-a's.

	sender.mu.Lock()
	n := len(sender.pending)
	sender.mu.Unlock()
	if n != 1 {
		t.Fatalf("pending after EndRun = %d, want 1 (r-a's earlier, unrelated event kept)", n)
	}
	tick <- time.Now()
	b := waitForBatch(t, received)
	if len(b.Events) != 1 || b.Events[0].RunID != "r-a" {
		t.Errorf("got %+v, want exactly r-a's event", b.Events)
	}
}

func TestTraceSenderFlushWithNothingPendingIsANoOp(t *testing.T) {
	srv, received := newRecordingServer(t, func(TraceBatch) int { return http.StatusOK })
	sender, tick := newTestSender(t, srv)
	sender.BeginRun("r-empty")
	tick <- time.Now() // nothing was ever Emit-ted.
	select {
	case b := <-received:
		t.Fatalf("server received a batch with nothing pending: %+v", b)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestTraceSenderDropsABatchOnATransportError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	unreachable := srv.URL
	srv.Close() // nothing listens there now -- every POST is a transport error.

	control := &Control{BaseURL: unreachable, Convo: "convo-abc12", HTTP: &http.Client{Timeout: 2 * time.Second}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	tick := make(chan time.Time)
	sender := NewTraceSender(ctx, control, tick)
	sender.BeginRun("r-down")
	sender.Emit(TraceEvent{Kind: TraceKindText, Text: "x"})

	done := make(chan struct{})
	go func() {
		tick <- time.Now()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("flushing against an unreachable server hung instead of dropping the batch")
	}
}

func TestTraceSenderRunExitsWhenItsContextIsCancelled(t *testing.T) {
	control := &Control{BaseURL: "http://unused.invalid", Convo: "convo-abc12", HTTP: &http.Client{}}
	s := &TraceSender{control: control, stopped: make(map[string]bool), flushNow: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan struct{})
	go func() {
		s.run(ctx, make(chan time.Time))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("run did not exit once its context was cancelled")
	}
}

func TestNilTraceSenderIsAPermanentlyOffSender(t *testing.T) {
	var s *TraceSender
	s.BeginRun("r1")                                   // must not panic
	s.Emit(TraceEvent{Kind: TraceKindText, Text: "x"}) // must not panic
	s.EndRun()                                         // must not panic
}

func TestTruncateUTF8NeverSplitsARune(t *testing.T) {
	// "é" is two bytes (0xC3 0xA9) -- landing the cut exactly between them
	// must back off to the rune boundary rather than emit an invalid byte
	// sequence (runtimes/ollama's own clip() in report.go makes the same
	// call, for the same reason).
	s := strings.Repeat("a", 9) + "é" // 9 ASCII bytes + a 2-byte rune = 11 bytes.
	const cut = 10                    // lands on the rune's second byte.
	got := truncateUTF8(s, cut)
	if got != strings.Repeat("a", 9) {
		t.Errorf("truncateUTF8(_, %d) = %q, want the whole rune dropped", cut, got)
	}
	if !utf8.ValidString(got) {
		t.Errorf("result is not valid UTF-8: %q", got)
	}
}
