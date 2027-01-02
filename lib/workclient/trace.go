// POST /work/trace plumbing: a runtime's OPTIONAL, live account of its own
// inflight run (docs/contracts/runtime.md's "Optional capabilities"). The
// wire shape here MIRRORS the manager's TraceEvent/TraceBatch in
// platform/manager/internal/conversations/contract/work.go field for field —
// see workclient.go's own top comment: the wire format is the contract, not
// the Go type.
package workclient

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"
	"unicode/utf8"
)

// TraceEvent is one line of a run's trace, posted in a TraceBatch.
type TraceEvent struct {
	Convo      string `json:"convo"`
	RunID      string `json:"runId"`
	Seq        int64  `json:"seq"`
	Kind       string `json:"kind"`
	Text       string `json:"text,omitempty"`
	ToolCallID string `json:"toolCallId,omitempty"`
	Tool       string `json:"tool,omitempty"`
	Arguments  string `json:"arguments,omitempty"`
	Output     string `json:"output,omitempty"`
	Success    *bool  `json:"success,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
}

// TraceBatch is the POST /work/trace body -- one or more events flushed
// together.
type TraceBatch struct {
	Events []TraceEvent `json:"events"`
}

// Trace event kinds the manager accepts (docs/contracts/runtime.md's Enums
// table). RT-7: a runtime omits any kind its own vendor does not expose, and
// never synthesizes one -- this list is what the WIRE allows, not a promise
// every runtime emits all five.
const (
	TraceKindThinking   = "thinking"
	TraceKindText       = "text"
	TraceKindToolStart  = "tool.start"
	TraceKindToolUpdate = "tool.update"
	TraceKindToolEnd    = "tool.end"
)

// Trace bounds (design D8) -- starting points pending measurement, not a
// promise these values never move.
const (
	TraceFlushInterval     = 100 * time.Millisecond
	MaxTraceBatchBytes     = 256 * 1024
	MaxTraceArgumentsBytes = 8 * 1024
	MaxTraceOutputBytes    = 32 * 1024
)

// maxBufferedTraceEvents is a backstop independent of MaxTraceBatchBytes: a
// run emitting many near-empty events (little text, no arguments) stays
// under the byte bound while still growing the slice without limit. Sized
// well past one run's realistic turn count so a conforming runtime never
// notices it.
const maxBufferedTraceEvents = 2048

// TraceSender buffers one pod's trace events and posts them to
// $CONTROL_URL/work/trace, per design D7: tracing must never cost the run.
//
// Emit never does network I/O -- only NewTraceSender's own goroutine POSTs,
// woken by a tick or by Emit's own batch crossing MaxTraceBatchBytes. A
// failed or refused POST drops that batch outright, except a 404, which
// stops sending for the run the batch named (RT-6, RT-6.1) until BeginRun
// names it again.
//
// Safe for concurrent use: every exported method but the constructor takes
// the one mutex guarding the pending batch and the per-run state, so a
// runtime whose vendor events arrive on more than one goroutine needs
// nothing extra.
type TraceSender struct {
	control *Control

	mu           sync.Mutex
	runID        string // "" = no active run; Emit is a no-op.
	seq          int64
	pending      []TraceEvent
	pendingBytes int             // Running total of pending's own encoded size -- tracked incrementally so Emit never re-marshals the whole batch.
	stopped      map[string]bool // Run ids a 404 disabled.

	flushNow chan struct{} // Buffered(1): a non-blocking "flush early" nudge.
}

// NewTraceSender starts the sender's background goroutine and returns the
// handle every Emit call goes through. The caller owns ctx -- cancelling it
// stops the goroutine -- and owns tick's lifetime: production code passes a
// time.Ticker's channel set to TraceFlushInterval, and a test passes its own
// channel so it can trigger a flush deterministically instead of sleeping on
// a real clock.
func NewTraceSender(ctx context.Context, control *Control, tick <-chan time.Time) *TraceSender {
	s := &TraceSender{
		control:  control,
		stopped:  make(map[string]bool),
		flushNow: make(chan struct{}, 1),
	}
	go s.run(ctx, tick)
	return s
}

// BeginRun scopes every following Emit to runID and restarts the per-run
// sequence counter at 1 (design D4 -- gaps are visible, never repaired, but
// each run gets its own count). A run id a 404 stopped earlier gets a clean
// verdict, so a reused id (never happens in practice, but Emit must not stay
// stuck if it ever did) is not stuck silenced. A caller that never reaches
// EndRun for the run being replaced (an exit mid-run) leaves that run's own
// pending events in the buffer, each still tagged with its own RunID -- the
// manager discards a trace event naming a run that is no longer the
// conversation's inflight one (the runtime-trace spec's "A post for a
// finished run"), so there is nothing here for the sender itself to clean up.
//
// A nil *TraceSender is a valid, permanently-off sender -- every method
// checks for it first, so a runtime that never calls NewTraceSender (or a
// test building an Agent with no Trace at all) can still call BeginRun,
// Emit and EndRun unconditionally.
func (s *TraceSender) BeginRun(runID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runID = runID
	s.seq = 0
	delete(s.stopped, runID)
}

// EndRun scopes Emit back to no run, dropping this run's own unflushed
// events (the manager would only discard them anyway once they post, since
// the run is no longer inflight -- dropping them here just skips that wasted
// POST) and forgetting its "stopped by 404" verdict so the map never grows
// past one run's worth.
func (s *TraceSender) EndRun() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runID == "" {
		return
	}
	kept := s.pending[:0]
	keptBytes := 0
	for i := range s.pending {
		if s.pending[i].RunID != s.runID {
			keptBytes += jsonSize(s.pending[i])
			kept = append(kept, s.pending[i])
		}
	}
	s.pending = kept
	s.pendingBytes = keptBytes
	delete(s.stopped, s.runID)
	s.runID = ""
}

// Emit buffers one event for delivery, filling in Convo/RunID/Seq from the
// sender's own state and truncating Arguments/Output to their bound (D8).
// A call with no active run, or one BeginRun has not named yet, or one a
// 404 stopped, is silently dropped -- the same as a buffer that is full.
func (s *TraceSender) Emit(event TraceEvent) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.runID == "" || s.stopped[s.runID] || len(s.pending) >= maxBufferedTraceEvents {
		s.mu.Unlock()
		return
	}
	s.seq++
	event.Convo = s.control.Convo
	event.RunID = s.runID
	event.Seq = s.seq
	truncateTraceEvent(&event)
	s.pending = append(s.pending, event)
	s.pendingBytes += jsonSize(event)
	overBound := s.pendingBytes >= MaxTraceBatchBytes
	s.mu.Unlock()
	if overBound {
		select {
		case s.flushNow <- struct{}{}:
		default:
		}
	}
}

// run is the sender's one goroutine: every POST happens here, never on an
// Emit caller's own goroutine.
func (s *TraceSender) run(ctx context.Context, tick <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			s.flush(ctx)
		case <-s.flushNow:
			s.flush(ctx)
		}
	}
}

// flush posts whatever is pending, if anything, and clears it either way --
// design D7 means a dropped batch is simply gone, never retried.
func (s *TraceSender) flush(ctx context.Context) {
	s.mu.Lock()
	batch := s.pending
	s.pending = nil
	s.pendingBytes = 0
	s.mu.Unlock()
	if len(batch) == 0 {
		return
	}
	s.post(ctx, batch)
}

// post sends one batch. Every outcome but a 404 drops it silently: a
// transport error, a timeout, a 400 (a bound this sender's own truncation
// should have already prevented) and a 5xx all mean the SAME thing to a
// capability that must never cost the run -- try again next flush, never
// this one again. A 404 means the manager does not know this route (an
// older build) or this conversation at all, so RT-6.1 stops the runs this
// batch named until their own BeginRun names them again.
func (s *TraceSender) post(ctx context.Context, batch []TraceEvent) {
	body, err := json.Marshal(TraceBatch{Events: batch})
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.control.BaseURL+"/work/trace", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.control.HTTP.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		s.stopRuns(batch)
	}
}

func (s *TraceSender) stopRuns(batch []TraceEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range batch {
		s.stopped[batch[i].RunID] = true
	}
}

// truncateTraceEvent cuts Arguments/Output to their bound (D8), never
// splitting a multi-byte rune, and marks the event Truncated when either
// did. Mirrors runtimes/ollama's own clip() (report.go) for the same
// reason: vendor-sourced text may end mid-rune at a byte bound.
func truncateTraceEvent(ev *TraceEvent) {
	if len(ev.Arguments) > MaxTraceArgumentsBytes {
		ev.Arguments = truncateUTF8(ev.Arguments, MaxTraceArgumentsBytes)
		ev.Truncated = true
	}
	if len(ev.Output) > MaxTraceOutputBytes {
		ev.Output = truncateUTF8(ev.Output, MaxTraceOutputBytes)
		ev.Truncated = true
	}
}

func truncateUTF8(s string, n int) string {
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// jsonSize is the exact encoded size of v, used only to compare against
// MaxTraceBatchBytes -- every TraceEvent field is a string, an int64, a bool
// or a *bool, so Marshal cannot fail.
func jsonSize(v any) int {
	b, _ := json.Marshal(v)
	return len(b)
}
