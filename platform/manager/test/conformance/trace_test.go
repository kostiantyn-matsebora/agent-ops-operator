//go:build conformance

package conformance

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The run-trace conformance set (docs/contracts/runtime.md's POST
// /work/trace, docs/contracts/channel-adapter.md's GET
// /channel/trace/stream). Two scenarios:
//
//   - TestRuntimeOllamaTraceConformance drives the real runtimes/ollama
//     binary (the one shipped runtime design.md's D11 row confirms emits
//     tool.start/tool.end) through a traced run, and pins RT-6/RT-6.1/RT-7
//     plus the fake's own trace-stream fan-out (MGR-16/MGR-17).
//   - TestChannelUnsubscribedAdapterConformance proves the new capability
//     is additive: a channel adapter that never dials the trace stream
//     (OPS-28) is unaffected by it, reusing channel_test.go's own telegram
//     fixtures.
//
// Reach (MGR-17) is proven only for its two cheap halves here — a
// stateAccess subscriber sees a run it has no channel binding to, and a
// subscriber with neither stateAccess nor a binding sees none of it. The
// "members it caused" half of MGR-17's rule is NOT modeled in
// FakeManager's traceReachesLocked (fakemanager_handlers.go) — that rule's
// own unit tests already cover it against the real
// internal/channels/handler/tracereach.go, and reproducing a causedBy chain
// in this black-box fake would prove the manager's own logic a second time
// rather than the runtime/adapter side this suite exists for.

// Trace event kinds (docs/contracts/runtime.md's "Enums" table) — named here
// once rather than spelling the wire string at each assertion.
const (
	traceKindText       = "text"
	traceKindToolStart  = "tool.start"
	traceKindToolEnd    = "tool.end"
	traceKindToolUpdate = "tool.update"
	traceKindThinking   = "thinking"
)

// runtimeOllamaTraceUnit builds a work unit whose prompt selects
// FakeOllama's "slowcalls" directive (fakeollama.go), with the allowlist
// opened for Bash — the one scenario this suite needs a tool call that
// spans real wall-clock time for: a deterministic window for the trace
// sender's own 100ms ticker to flush at least the tool.start event before
// the run ends and drops it (TraceSender.EndRun's own documented behavior).
func runtimeOllamaTraceUnit(runID, convo string) map[string]any {
	return runtimeOllamaUnit(runID, convo, "slowcalls now", map[string]any{"allowedTools": "Bash", "toolsMode": "overwrite"})
}

// tracePostsFor filters mgr's recorded POST /work/trace calls to the ones
// naming runID in at least one event.
func tracePostsFor(mgr *FakeManager, runID string) []TracePost {
	var out []TracePost
	for _, p := range mgr.TracePosts() {
		for _, e := range p.Events {
			if rid, _ := e["runId"].(string); rid == runID {
				out = append(out, p)
				break
			}
		}
	}
	return out
}

// traceStreamSubscriber dials GET /channel/trace/stream as adapter and
// decodes each "trace" SSE frame's data line onto the returned channel
// until the test ends.
func traceStreamSubscriber(t *testing.T, mgr *FakeManager, adapter string) <-chan map[string]any {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mgr.URL()+"/channel/trace/stream?adapter="+adapter, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+mgr.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /channel/trace/stream?adapter=%s: %s", adapter, resp.Status)
	}
	events := make(chan map[string]any, 64)
	go func() {
		defer close(events)
		sc := bufio.NewScanner(resp.Body)
		var data string
		for sc.Scan() {
			line := sc.Text()
			if after, ok := strings.CutPrefix(line, "data: "); ok {
				data = after
				continue
			}
			if line != "" || data == "" {
				continue
			}
			var e map[string]any
			if json.Unmarshal([]byte(data), &e) == nil {
				select {
				case events <- e:
				default:
				}
			}
			data = ""
		}
	}()
	return events
}

// drainTraceEvents reads every event already waiting on ch plus anything
// that arrives within window, then returns. Used only after the server
// side of a fan-out is already confirmed (via TracePosts), so window is a
// bound on a round trip already in flight, never a wait for work to start.
func drainTraceEvents(ch <-chan map[string]any, window time.Duration) []map[string]any {
	var out []map[string]any
	deadline := time.After(window)
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, e)
		case <-deadline:
			return out
		}
	}
}

// TestRuntimeOllamaTraceConformance drives one long-lived runtimes/ollama
// process through a traced run and the two failure modes tracing must
// survive, against one conversation — mirroring runtime_test.go's own
// shape for the non-trace contract.
func TestRuntimeOllamaTraceConformance(t *testing.T) {
	mgr := NewFakeManager(t, "trace-token")
	ollama := NewFakeOllama(t)
	bin := build(t, "runtimes/ollama")
	const convo = "trace-convo"
	env := []string{
		"CONTROL_URL=" + mgr.URL(),
		"CONVO_ID=" + convo,
		"OLLAMA_URL=" + ollama.URL(),
		"POD_NAME=trace-pod",
		"WORKSPACE=" + t.TempDir(),
		"HOME=" + t.TempDir(),
		"RUNTIME_IDLE_TTL_M=10",
	}
	p := start(t, "runtime-ollama-trace", bin, env)

	// MGR-16/MGR-17: one subscriber with stateAccess, one with neither
	// stateAccess nor a channel binding — both opened before any run so the
	// fan-out has somewhere to deliver from the first batch.
	mgr.SetTraceStateAccess("reach-all")
	allEvents := traceStreamSubscriber(t, mgr, "reach-all")
	noneEvents := traceStreamSubscriber(t, mgr, "reach-none")

	runtimeOllamaTraceAssertWellFormedBatches(t, mgr, convo)
	runtimeOllamaTraceAssertReach(t, "trace-normal", allEvents, noneEvents)
	runtimeOllamaTraceAssertRT6_1(t, mgr, convo)
	runtimeOllamaTraceAssertRT6Absorbed(t, mgr, convo)

	if p.Exited() {
		t.Fatalf("tracing must never cost the run: the runtime exited unexpectedly:\n%s", p.Output())
	}
}

// runtimeOllamaTraceAssertWellFormedBatches drives one real tool-call round
// trip through the traced runtime and pins the wire shape
// docs/contracts/runtime.md's POST /work/trace defines: convo/runId/seq/kind
// present on every event (API-13), seq increasing within the run, and only
// the kinds ollama's own wire format can ever produce — tool.start/tool.end
// and text, never tool.update or thinking (RT-7, design.md's D11 row).
func runtimeOllamaTraceAssertWellFormedBatches(t *testing.T, mgr *FakeManager, convo string) {
	t.Helper()
	const runID = "trace-normal"
	c := runtimeOllamaRun(t, mgr, runtimeOllamaTraceUnit(runID, convo))
	if c.Raw["status"] != "succeeded" {
		t.Fatalf("trace-normal: %+v", c.Raw)
	}

	posts := tracePostsFor(mgr, runID)
	if len(posts) == 0 {
		t.Fatalf("a traced run must post at least one trace batch, none arrived for %s", runID)
	}
	var lastSeq int64 = -1
	sawToolStart := false
	for _, post := range posts {
		if post.Status != http.StatusOK {
			t.Fatalf("an unrejected batch must be accepted: %+v", post)
		}
		for _, e := range post.Events {
			runtimeOllamaTraceAssertEventShape(t, e, convo, runID)
			seq, _ := e["seq"].(float64)
			if int64(seq) <= lastSeq {
				t.Fatalf("seq must increase within a run, got %v after %d: %+v", e["seq"], lastSeq, e)
			}
			lastSeq = int64(seq)
			if e["kind"] == traceKindToolStart {
				sawToolStart = true
				if e["tool"] != "Bash" {
					t.Fatalf("tool.start must name the tool: %+v", e)
				}
			}
		}
	}
	if !sawToolStart {
		t.Fatalf("the slowcalls scenario's deliberate sleep must give at least the tool.start event a flush window before the run ends: %+v", posts)
	}
}

// runtimeOllamaTraceAssertEventShape pins API-13 (every field present) and
// RT-7 (only the kinds ollama's vendor can actually produce).
func runtimeOllamaTraceAssertEventShape(t *testing.T, e map[string]any, convo, runID string) {
	t.Helper()
	for _, key := range []string{"convo", "runId", "seq", "kind"} {
		if _, ok := e[key]; !ok {
			t.Fatalf("API-13: every trace event must carry %q: %+v", key, e)
		}
	}
	if e["convo"] != convo || e["runId"] != runID {
		t.Fatalf("a trace event must name this run's own convo/runId, got %+v", e)
	}
	switch e["kind"] {
	case traceKindText, traceKindToolStart, traceKindToolEnd:
	case traceKindToolUpdate, traceKindThinking:
		t.Fatalf("ollama's wire format never produces %q (RT-7, design D11): %+v", e["kind"], e)
	default:
		t.Fatalf("unexpected trace kind %v: %+v", e["kind"], e)
	}
}

// runtimeOllamaTraceAssertReach pins MGR-16 (a stateAccess subscriber sees a
// run it has no channel binding to) and MGR-17 (a subscriber with neither
// stateAccess nor a binding sees none of it) — the subscriber side of the
// exact fan-out the previous assertion already proved was posted.
func runtimeOllamaTraceAssertReach(t *testing.T, runID string, allEvents, noneEvents <-chan map[string]any) {
	t.Helper()
	var seen []map[string]any
	waitFor(t, "the stateAccess subscriber to see this run's trace", 5*time.Second, func() bool {
		seen = append(seen, drainTraceEvents(allEvents, 50*time.Millisecond)...)
		for _, e := range seen {
			if e["runId"] == runID {
				return true
			}
		}
		return false
	})
	for _, e := range drainTraceEvents(noneEvents, 300*time.Millisecond) {
		if e["runId"] == runID {
			t.Fatalf("a subscriber with no reach to this conversation must see none of its trace (MGR-17): %+v", e)
		}
	}
}

// runtimeOllamaTraceAssertRT6_1 pins RT-6.1: a 404 (here, a run id this fake
// was told to no longer know) ends tracing for that run alone, and the run
// itself still completes and reports normally through POST /work/done.
func runtimeOllamaTraceAssertRT6_1(t *testing.T, mgr *FakeManager, convo string) {
	t.Helper()
	const runID = "trace-404"
	mgr.RejectWorkTraceRun(runID)
	c := runtimeOllamaRun(t, mgr, runtimeOllamaTraceUnit(runID, convo))
	if c.Raw["status"] != "succeeded" {
		t.Fatalf("a 404'd trace must never cost the run itself: %+v", c.Raw)
	}
	posts := tracePostsFor(mgr, runID)
	if len(posts) == 0 {
		t.Fatalf("expected at least one attempted trace post before the 404 took effect")
	}
	for _, p := range posts {
		if p.Status != http.StatusNotFound {
			t.Fatalf("every post naming the 404'd run must be refused 404: %+v", p)
		}
	}
}

// runtimeOllamaTraceAssertRT6Absorbed pins RT-6: an injected 5xx from the
// manager is dropped, never retried, and never costs the run either.
func runtimeOllamaTraceAssertRT6Absorbed(t *testing.T, mgr *FakeManager, convo string) {
	t.Helper()
	const runID = "trace-500"
	mgr.RejectWorkTrace(http.StatusInternalServerError)
	defer mgr.RejectWorkTrace(0)
	c := runtimeOllamaRun(t, mgr, runtimeOllamaTraceUnit(runID, convo))
	if c.Raw["status"] != "succeeded" {
		t.Fatalf("an absorbed trace failure must never cost the run: %+v", c.Raw)
	}
	posts := tracePostsFor(mgr, runID)
	if len(posts) == 0 {
		t.Fatalf("expected at least one attempted trace post during the injected failure")
	}
	for _, p := range posts {
		if p.Status != http.StatusInternalServerError {
			t.Fatalf("every post during the injected failure must see it, never a silent success: %+v", p)
		}
	}
	if len(posts) > 5 {
		t.Fatalf("a dropped batch is never retried (design D7) — %d attempts for one short run looks like a retry storm", len(posts))
	}
}

// TestChannelUnsubscribedAdapterConformance proves OPS-28/OPS-26's "a
// channel adapter that never dials GET /channel/trace/stream owes nothing
// new": channels/telegram runs its ordinary ensure-topic/send scenario
// (channel_test.go's own fixtures) while an UNRELATED trace batch arrives at
// the fake for a different pod entirely, and neither side notices the
// other.
func TestChannelUnsubscribedAdapterConformance(t *testing.T) {
	mgr := NewFakeManager(t, "adapter-token")
	mgr.ContractVersion = "4"
	bot := tgStartFakeBotAPI(t)
	tgStartAdapterWithTwoChannels(t, mgr, bot)

	code, _ := postJSON(t, mgr.URL()+"/work/trace",
		[]byte(`{"events":[{"convo":"c-unrelated","runId":"r-unrelated","seq":1,"kind":"text","text":"hi"}]}`), nil)
	if code != http.StatusOK {
		t.Fatalf("an unrelated trace post must be accepted on its own terms, got %d", code)
	}

	topic := tgEnsureTopicAndAssertContract(t, mgr, bot)
	tgSendAndAssertRendered(t, mgr, bot, topic)

	if reqs := mgr.TraceStreamRequests(); len(reqs) != 0 {
		t.Fatalf("channels/telegram never subscribes to the trace stream, so OPS-28's opt-in must stay empty: %v", reqs)
	}
	if posts := mgr.TracePosts(); len(posts) != 1 {
		t.Fatalf("only the one unrelated trace post this test made itself must be recorded, telegram adds none: %+v", posts)
	}
}
