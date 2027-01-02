package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func withHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
}

// multi-repo-workspace: START_DIR, when set, wins; absent, startDirectory
// falls back to WORKSPACE itself rather than reporting nothing.
func TestStartDirectoryFallsBackToWorkspace(t *testing.T) {
	t.Setenv("WORKSPACE", "/workspace")
	t.Setenv("START_DIR", "")
	if got := startDirectory(); got != "/workspace" {
		t.Fatalf("absent START_DIR must fall back to WORKSPACE, got %q", got)
	}
	t.Setenv("START_DIR", "/workspace/services/api")
	if got := startDirectory(); got != "/workspace/services/api" {
		t.Fatalf("a set START_DIR must win, got %q", got)
	}
}

// Identical input, identical report. The stub is an instrument; a result that
// varied between runs would turn every failure into a question about variance.
func TestSameInputSameReport(t *testing.T) {
	withHome(t)
	u := unit{RunID: "r1", Convo: "c", PromptText: "# Direct task\n\nThe user sent this task:\n\n> echo hello there\n\nYou are running headless.\n"}
	a, _ := perform(u)
	b, _ := perform(u)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("reports differ:\n%+v\n%+v", a, b)
	}
	if a.Result != "[stub] hello there" || a.Status != "succeeded" || a.Continuity != "new" || a.RuntimeContextID != "stub-ctx-c-r1" {
		t.Fatalf("echo report: %+v", a)
	}
}

// Each directive guards a named mechanism, so its report shape is pinned.
func TestDirectives(t *testing.T) {
	withHome(t)
	first := func(text string) report {
		r, ok := perform(unit{RunID: "r", Convo: "c", PromptVars: map[string]string{"USER_TASK": text}})
		if !ok {
			t.Fatalf("%q must report", text)
		}
		return r
	}
	if r := first("fail now"); r.Status != "failed" || r.ExitCode == nil || *r.ExitCode != 1 {
		t.Fatalf("fail: %+v", r)
	}
	if r := first("no-context"); r.RuntimeContextID != "" || r.Continuity != "new" || r.Status != "succeeded" {
		t.Fatalf("no-context: %+v", r)
	}
	if r := first("storage-outage"); r.Continuity != "unavailable" || r.Status != "failed" || r.ContinuityReason == "" {
		t.Fatalf("storage-outage: %+v", r)
	}
	if r := first("plain words with no directive"); r.Result != "[stub] plain words with no directive" {
		t.Fatalf("default is echo: %+v", r)
	}
	for _, d := range []string{"die", "stall"} {
		if _, ok := perform(unit{RunID: "r", Convo: "c", PromptVars: map[string]string{"USER_TASK": d}}); ok {
			t.Fatalf("%s must not report", d)
		}
	}
}

// A handle that names nothing FAILS the next run instead of being carried
// forward: promised-and-lost. echo continues a handle whose file exists.
func TestStaleHandleFailsTheNextRun(t *testing.T) {
	withHome(t)
	stale, _ := perform(unit{RunID: "r1", Convo: "c", PromptVars: map[string]string{"USER_TASK": "stale-context"}})
	if stale.Status != "succeeded" || stale.RuntimeContextID != "stub-stale-c" {
		t.Fatalf("stale-context: %+v", stale)
	}
	next, _ := perform(unit{RunID: "r2", Convo: "c", RuntimeContextID: stale.RuntimeContextID, PromptVars: map[string]string{"USER_TASK": "echo again"}})
	if next.Status != "failed" || next.Continuity != "unavailable" {
		t.Fatalf("continuing a stale handle must fail the run: %+v", next)
	}
	// A real handle continues, and survives a "restart" (a new perform) as a file.
	ok1, _ := perform(unit{RunID: "r3", Convo: "c", PromptVars: map[string]string{"USER_TASK": "echo one"}})
	ok2, _ := perform(unit{RunID: "r4", Convo: "c", RuntimeContextID: ok1.RuntimeContextID, PromptVars: map[string]string{"USER_TASK": "echo two"}})
	if ok2.Status != "succeeded" || ok2.Continuity != "continued" || ok2.RuntimeContextID != ok1.RuntimeContextID {
		t.Fatalf("a kept handle must continue: %+v", ok2)
	}
	if _, err := os.Stat(contextsDir() + "/" + ok1.RuntimeContextID); err != nil {
		t.Fatalf("the handle must be a file on the context volume: %v", err)
	}
}

// The loop is a conforming client: poll with convo/pod/wait, report the run,
// and `die` exits WITHOUT reporting.
func TestContractLoopAndDie(t *testing.T) {
	withHome(t)
	var mu sync.Mutex
	var polls, reports []string
	units := []string{"echo hi", "die"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/work":
			polls = append(polls, r.URL.RawQuery)
			if len(units) == 0 {
				w.WriteHeader(204)
				return
			}
			u := unit{RunID: "r" + string(rune('0'+len(polls))), Convo: "c", PromptVars: map[string]string{"USER_TASK": units[0]}}
			units = units[1:]
			_ = json.NewEncoder(w).Encode(u)
		case "/work/done":
			var rep report
			_ = json.NewDecoder(r.Body).Decode(&rep)
			reports = append(reports, rep.Result)
			w.WriteHeader(204)
		}
	}))
	defer srv.Close()
	exited := make(chan int, 1)
	go func() {
		// exit only records: run returns right after calling it.
		_ = run(srv.URL, "c", "pod-1", time.Minute, func(code int) { exited <- code })
	}()
	select {
	case code := <-exited:
		if code != 3 {
			t.Fatalf("die must exit 3, got %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the loop never reached die")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reports) != 1 || reports[0] != "[stub] hi" {
		t.Fatalf("exactly the echo run is reported, die reports nothing: %v", reports)
	}
	if polls[0] != "convo=c&pod=pod-1&wait=25" {
		t.Fatalf("poll query: %q", polls[0])
	}
}

// The calls directive reports the turns and tool calls the system lane
// asserts the manager turns into hops; every other directive reports none.
func TestCallsDirectiveReportsTurnsAndToolCalls(t *testing.T) {
	withHome(t)
	r, ok := perform(unit{RunID: "r", Convo: "c", PromptVars: map[string]string{"USER_TASK": "calls"}})
	if !ok || r.Status != "succeeded" || len(r.Turns) != 2 || len(r.ToolCalls) != 1 || r.ToolCalls[0].Server != "stub" {
		t.Fatalf("calls: %+v", r)
	}
	body, _ := json.Marshal(r)
	var wire map[string]any
	_ = json.Unmarshal(body, &wire)
	if _, has := wire["turns"]; !has {
		t.Fatalf("turns must be on the wire: %s", body)
	}
	echo, _ := perform(unit{RunID: "r", Convo: "d", PromptVars: map[string]string{"USER_TASK": "echo hi"}})
	if echo.Turns != nil || echo.ToolCalls != nil {
		t.Fatalf("echo reports no calls: %+v", echo)
	}
}

// The hold directive keeps the unit inflight for the seconds it names and
// then reports like echo; a bare hold falls back to thirty seconds.
func TestHoldDirectiveNamesItsWindowAndSucceeds(t *testing.T) {
	withHome(t)
	r, ok := perform(unit{RunID: "r", Convo: "c", PromptVars: map[string]string{"USER_TASK": "hold 7 for the lane"}})
	if !ok || r.Status != "succeeded" || r.Result != "[stub] held for 7s" {
		t.Fatalf("hold 7: %+v", r)
	}
	if got := holdFor(""); got != 30*time.Second {
		t.Fatalf("a bare hold is thirty seconds, got %s", got)
	}
	if got := holdFor("soon"); got != 30*time.Second {
		t.Fatalf("a non-number falls back to thirty seconds, got %s", got)
	}
}

// The trace directive succeeds and echoes the marker, exactly like echo —
// perform() itself never touches the network (system task 6.1's
// postTraceBatch call lives in run(), covered below).
func TestTraceDirectiveSucceedsAndEchoesTheMarker(t *testing.T) {
	withHome(t)
	r, ok := perform(unit{RunID: "r", Convo: "c", PromptVars: map[string]string{"USER_TASK": "trace kiwi-1"}})
	if !ok || r.Status != "succeeded" || r.Result != "[stub] traced kiwi-1" {
		t.Fatalf("trace kiwi-1: %+v", r)
	}
	if r.RuntimeContextID == "" {
		t.Fatalf("a trace run must still mint/continue a context handle like echo: %+v", r)
	}
}

// The trace directive posts its batch to POST /work/trace, naming the SAME
// convo/runId the unit itself carried and the marker on every event, BEFORE
// it reports to POST /work/done — the inflight window design D6 restricts a
// trace post to.
func TestTraceDirectivePostsABatchForTheInflightRunBeforeReporting(t *testing.T) {
	withHome(t)
	old := traceDelay
	traceDelay = time.Millisecond
	t.Cleanup(func() { traceDelay = old })

	var mu sync.Mutex
	var tracedAt, reportedAt time.Time
	var batch traceBatchWire
	served := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/work":
			if served {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			served = true
			_ = json.NewEncoder(w).Encode(unit{RunID: "r1", Convo: "c1", PromptVars: map[string]string{"USER_TASK": "trace marker-xyz"}})
		case "/work/trace":
			tracedAt = time.Now()
			_ = json.NewDecoder(r.Body).Decode(&batch)
			w.WriteHeader(http.StatusOK)
		case "/work/done":
			reportedAt = time.Now()
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	exited := make(chan time.Time, 1)
	go func() { _ = run(srv.URL, "c1", "pod-1", time.Second, func(int) { exited <- time.Now() }) }()
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("the loop never went idle")
	}

	mu.Lock()
	defer mu.Unlock()
	if tracedAt.IsZero() {
		t.Fatal("the trace directive never posted a batch")
	}
	if tracedAt.After(reportedAt) {
		t.Fatalf("the trace batch must be posted BEFORE the run reports, while it is still inflight: traced %s, reported %s", tracedAt, reportedAt)
	}
	if len(batch.Events) != 3 {
		t.Fatalf("the batch must carry exactly three events (text, tool.start, tool.end): %+v", batch)
	}
	kinds := map[string]traceEventWire{}
	lastSeq := 0
	for _, ev := range batch.Events {
		if ev.Convo != "c1" || ev.RunID != "r1" {
			t.Fatalf("every event must name the SAME convo/runId the unit itself carried: %+v", ev)
		}
		if ev.Seq <= lastSeq {
			t.Fatalf("Seq must be unique and increasing across the batch, got %d after %d: %+v", ev.Seq, lastSeq, ev)
		}
		lastSeq = ev.Seq
		kinds[ev.Kind] = ev
	}
	if kinds["text"].Text != "thinking about marker-xyz" {
		t.Fatalf("text event: %+v", kinds["text"])
	}
	if kinds["tool.start"].Arguments != "marker-xyz" || kinds["tool.start"].ToolCallID == "" {
		t.Fatalf("tool.start event: %+v", kinds["tool.start"])
	}
	if kinds["tool.end"].Output != "marker-xyz" || kinds["tool.end"].ToolCallID != kinds["tool.start"].ToolCallID {
		t.Fatalf("tool.end event must pair with tool.start's own ToolCallID: %+v", kinds["tool.end"])
	}
}

// A failing POST /work/trace never fails the run, and is tried exactly
// once — the cost RT-6 forbids a trace sender from ever imposing on the
// report below (design D7).
func TestTraceDirectiveSurvivesAFailedTracePostWithOneAttempt(t *testing.T) {
	withHome(t)
	old := traceDelay
	traceDelay = time.Millisecond
	t.Cleanup(func() { traceDelay = old })

	var mu sync.Mutex
	traceAttempts := 0
	var doneStatus string
	served := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/work":
			if served {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			served = true
			_ = json.NewEncoder(w).Encode(unit{RunID: "r1", Convo: "c1", PromptVars: map[string]string{"USER_TASK": "trace marker-fail"}})
		case "/work/trace":
			traceAttempts++
			w.WriteHeader(http.StatusInternalServerError)
		case "/work/done":
			var body struct {
				Status string `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			doneStatus = body.Status
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	exited := make(chan time.Time, 1)
	go func() { _ = run(srv.URL, "c1", "pod-1", time.Second, func(int) { exited <- time.Now() }) }()
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("the loop never went idle")
	}

	mu.Lock()
	defer mu.Unlock()
	if traceAttempts != 1 {
		t.Fatalf("a failing trace post must be tried exactly once, never retried: got %d attempts", traceAttempts)
	}
	if doneStatus != "succeeded" {
		t.Fatalf("a failed trace post must never fail the run: /work/done status %q", doneStatus)
	}
}

// The wiring directive echoes back the allowedTools/toolsMode this unit
// carried and the MCP server keys found in MCP_CONFIG's file, and logs a
// narrowing for any scoped shell pattern — the fact 9.4/9.5 need, with no
// agent asked to demonstrate it live.
func TestWiringDirectiveReportsAllowedToolsAndMCPServers(t *testing.T) {
	withHome(t)
	t.Run("no MCP_CONFIG set reports no servers", func(t *testing.T) {
		r, ok := perform(unit{RunID: "r", Convo: "c", AllowedTools: "Read,Grep,Glob",
			PromptVars: map[string]string{"USER_TASK": "wiring"}})
		if !ok || r.Status != "succeeded" {
			t.Fatalf("wiring: %+v", r)
		}
		want := "[stub] wiring allowedTools=[Read,Grep,Glob] toolsMode=[] agentFile=[] workspace=[] startDir=[] mcp=[] repoContext=[]"
		if r.Result != want {
			t.Fatalf("wiring result: got %q want %q", r.Result, want)
		}
	})
	t.Run("a mounted mcp.json's server keys are reported, sorted", func(t *testing.T) {
		dir := t.TempDir()
		path := dir + "/mcp.json"
		if err := os.WriteFile(path, []byte(`{"mcpServers":{"zeta":{},"alpha":{}}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("MCP_CONFIG", path)
		r, ok := perform(unit{RunID: "r", Convo: "c", AllowedTools: "Bash(kubectl:*)", ToolsMode: "overwrite",
			PromptVars: map[string]string{"USER_TASK": "wiring"}})
		if !ok || r.Status != "succeeded" {
			t.Fatalf("wiring: %+v", r)
		}
		want := "[stub] wiring allowedTools=[Bash(kubectl:*)] toolsMode=[overwrite] agentFile=[] workspace=[] startDir=[] mcp=[alpha,zeta] repoContext=[]"
		if r.Result != want {
			t.Fatalf("wiring result: got %q want %q", r.Result, want)
		}
	})
	t.Run("a scoped shell pattern logs its narrowing, a bare one does not", func(t *testing.T) {
		var buf bytes.Buffer
		log.SetOutput(&buf)
		t.Cleanup(func() { log.SetOutput(os.Stderr) })
		logScopedShellNarrowing("Read, Bash(kubectl:*), Bash")
		out := buf.String()
		if !strings.Contains(out, `scoped shell pattern "Bash(kubectl:*)" grants no built-in shell, narrowed`) {
			t.Fatalf("the narrowing line is missing: %q", out)
		}
		if strings.Count(out, "narrowed") != 1 {
			t.Fatalf("only the scoped pattern narrows: %q", out)
		}
	})
	t.Run("an unreadable MCP_CONFIG reports no servers rather than failing", func(t *testing.T) {
		t.Setenv("MCP_CONFIG", t.TempDir()+"/absent.json")
		r, ok := perform(unit{RunID: "r", Convo: "c", PromptVars: map[string]string{"USER_TASK": "wiring"}})
		if !ok || r.Status != "succeeded" || r.Result != "[stub] wiring allowedTools=[] toolsMode=[] agentFile=[] workspace=[] startDir=[] mcp=[] repoContext=[]" {
			t.Fatalf("wiring with an absent MCP_CONFIG: %+v", r)
		}
	})
	t.Run("agentFile and WORKSPACE/START_DIR are echoed exactly as this pod started with", func(t *testing.T) {
		t.Setenv("WORKSPACE", "/workspace")
		t.Setenv("START_DIR", "/workspace/services/api")
		r, ok := perform(unit{RunID: "r", Convo: "c", AgentFile: "/workspace/infra/agents/ops.md",
			PromptVars: map[string]string{"USER_TASK": "wiring"}})
		if !ok || r.Status != "succeeded" {
			t.Fatalf("wiring: %+v", r)
		}
		want := "[stub] wiring allowedTools=[] toolsMode=[] agentFile=[/workspace/infra/agents/ops.md] " +
			"workspace=[/workspace] startDir=[/workspace/services/api] mcp=[] repoContext=[]"
		if r.Result != want {
			t.Fatalf("wiring result: got %q want %q", r.Result, want)
		}
	})
	// member-shared-workspace, task 10.3: repoContext rides the unit exactly as
	// allowedTools/toolsMode/agentFile do — decoded and echoed back verbatim,
	// never interpreted (this stub loads no repository context either way).
	t.Run("repoContext omit is echoed verbatim", func(t *testing.T) {
		r, ok := perform(unit{RunID: "r", Convo: "c", RepoContext: "omit",
			PromptVars: map[string]string{"USER_TASK": "wiring"}})
		if !ok || r.Status != "succeeded" {
			t.Fatalf("wiring: %+v", r)
		}
		want := "[stub] wiring allowedTools=[] toolsMode=[] agentFile=[] workspace=[] startDir=[] mcp=[] repoContext=[omit]"
		if r.Result != want {
			t.Fatalf("wiring result: got %q want %q", r.Result, want)
		}
	})
}

// multi-repo-workspace's system-pack lane plants an uncommitted edit and
// proves a clone's layout through these two directives, since this image
// holds no shell to `cat`/`test -e` with. Pinned here at the unit tier so
// the wire shape the system lane parses off `run.Result` cannot drift
// silently underneath it.
func TestWriteThenReadRoundTripsAFileUnderWorkspace(t *testing.T) {
	withHome(t)
	t.Setenv("WORKSPACE", t.TempDir())
	w, ok := perform(unit{RunID: "r1", Convo: "c", PromptVars: map[string]string{"USER_TASK": "write scratch.txt hello-world"}})
	if !ok || w.Status != "succeeded" || w.Result != "[stub] wrote scratch.txt" {
		t.Fatalf("write: %+v", w)
	}
	r, ok := perform(unit{RunID: "r2", Convo: "c", RuntimeContextID: w.RuntimeContextID,
		PromptVars: map[string]string{"USER_TASK": "read scratch.txt"}})
	if !ok || r.Status != "succeeded" || r.Result != "[stub] read scratch.txt content=[hello-world]" {
		t.Fatalf("read: %+v", r)
	}
}

// A `write` directive's content is everything after the path's first space,
// kept verbatim — so a value containing its own spaces still round-trips.
func TestWriteKeepsContentAfterTheFirstSpaceVerbatim(t *testing.T) {
	withHome(t)
	t.Setenv("WORKSPACE", t.TempDir())
	if _, ok := perform(unit{RunID: "r1", Convo: "c", PromptVars: map[string]string{"USER_TASK": "write notes.txt two words"}}); !ok {
		t.Fatal("write must report")
	}
	r, ok := perform(unit{RunID: "r2", Convo: "c", PromptVars: map[string]string{"USER_TASK": "read notes.txt"}})
	if !ok || r.Result != "[stub] read notes.txt content=[two words]" {
		t.Fatalf("read: %+v", r)
	}
}

// A `write` directive whose target path is blocked by an existing file
// (one of its parent components is a plain file, not a directory) fails
// the run and names the path and the underlying cause, rather than
// reporting success or panicking.
func TestWriteDirectiveFailsWhenTheParentPathIsBlocked(t *testing.T) {
	withHome(t)
	workspace := t.TempDir()
	t.Setenv("WORKSPACE", workspace)
	blocker := filepath.Join(workspace, "blocked")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, ok := perform(unit{RunID: "r1", Convo: "c", PromptVars: map[string]string{"USER_TASK": "write blocked/scratch.txt hello"}})
	if !ok {
		t.Fatal("a write failure must still report")
	}
	if w.Status != "failed" || w.ExitCode == nil || *w.ExitCode != 1 {
		t.Fatalf("expected a failed report with exit code 1, got %+v", w)
	}
	if !strings.Contains(w.Result, "write blocked/scratch.txt failed") {
		t.Fatalf("result must name the path and that the write failed, got %q", w.Result)
	}
}

// A `read` of a path nothing wrote reports it is missing rather than
// failing the run — a layout assertion needs "absent" to be as confident an
// answer as "present" (the negative half of "one repository clones
// directly into WORKSPACE, never a named subdirectory").
func TestReadReportsMissingRatherThanFailing(t *testing.T) {
	withHome(t)
	t.Setenv("WORKSPACE", t.TempDir())
	r, ok := perform(unit{RunID: "r1", Convo: "c", PromptVars: map[string]string{"USER_TASK": "read nowhere.txt"}})
	if !ok || r.Status != "succeeded" || r.Result != "[stub] read nowhere.txt missing" {
		t.Fatalf("read of a missing file: %+v", r)
	}
}

// `read` reaches a two-or-more-repository layout's own named subdirectory —
// the positive half of the same layout assertion, proven against a file
// this test plants directly rather than through `write` (a real clone's
// shape, not this stub's own).
func TestReadReachesANamedSubdirectory(t *testing.T) {
	withHome(t)
	root := t.TempDir()
	t.Setenv("WORKSPACE", root)
	if err := os.MkdirAll(root+"/alpha", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root+"/alpha/alpha.txt", []byte("alpha marker\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, ok := perform(unit{RunID: "r1", Convo: "c", PromptVars: map[string]string{"USER_TASK": "read alpha/alpha.txt"}})
	if !ok || r.Result != "[stub] read alpha/alpha.txt content=[alpha marker\n]" {
		t.Fatalf("read a nested path: %+v", r)
	}
}

// Every OTHER directive must still ignore AllowedTools/ToolsMode exactly as
// before the stub decoded them — adding the fields must change nothing for
// a caller that never sends them.
func TestExistingDirectivesIgnoreTheNewWiringFields(t *testing.T) {
	withHome(t)
	r, ok := perform(unit{RunID: "r", Convo: "c", AllowedTools: "Bash", ToolsMode: "merge",
		PromptVars: map[string]string{"USER_TASK": "echo hi there"}})
	if !ok || r.Result != "[stub] hi there" || r.Status != "succeeded" {
		t.Fatalf("echo must be unaffected by AllowedTools/ToolsMode: %+v", r)
	}
}

// The idle clock measures time spent WAITING for work, so it restarts when a
// report lands. A hold longer than the TTL must not end the pod the moment it
// reports: the loop keeps polling for about one more TTL.
func TestIdleClockRestartsWhenAHeldRunReports(t *testing.T) {
	withHome(t)
	var mu sync.Mutex
	served := false
	var reportedAt time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/work":
			if served {
				w.WriteHeader(204)
				return
			}
			served = true
			_ = json.NewEncoder(w).Encode(unit{RunID: "r1", Convo: "c", PromptVars: map[string]string{"USER_TASK": "hold 1"}})
		case "/work/done":
			reportedAt = time.Now()
			w.WriteHeader(204)
		}
	}))
	defer srv.Close()

	ttl := 700 * time.Millisecond // shorter than the one-second hold
	exited := make(chan time.Time, 1)
	go func() { _ = run(srv.URL, "c", "pod-1", ttl, func(int) { exited <- time.Now() }) }()
	select {
	case at := <-exited:
		mu.Lock()
		defer mu.Unlock()
		if reportedAt.IsZero() {
			t.Fatal("the held run never reported")
		}
		if waited := at.Sub(reportedAt); waited < ttl-100*time.Millisecond {
			t.Fatalf("the pod exited %s after reporting, it must wait about one TTL (%s) first", waited, ttl)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the loop never exited on idle")
	}
}

// main() itself -- as opposed to run(), which every other test above calls
// directly with an injected exit -- echoes WORKSPACE/START_DIR in its own
// startup banner exactly as a real runtime does. main() passes the REAL
// os.Exit to run(), so it is launched in a background goroutine and never
// waited on: a long idle TTL and a CONTROL server that only ever answers
// 204 keep it polling harmlessly for the rest of the test binary's life,
// never reaching an exit path.
func TestMainLogsItsOwnStartupBanner(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	workspace := t.TempDir()
	t.Setenv("CONTROL_URL", srv.URL)
	t.Setenv("CONVO_ID", "convo-banner")
	t.Setenv("POD_NAME", "pod-banner")
	t.Setenv("RUNTIME_IDLE_TTL_M", "10")
	t.Setenv("WORKSPACE", workspace)
	t.Setenv("START_DIR", "")

	var buf safeBuffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	go main()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.String(), "workspace="+workspace) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	got := buf.String()
	if !strings.Contains(got, "workspace="+workspace) || !strings.Contains(got, "start="+workspace) {
		t.Fatalf("expected the startup banner naming the workspace (and start, defaulted to it), got %q", got)
	}
}

// safeBuffer is a bytes.Buffer safe for one goroutine to write to (main(),
// via the log package) while the test goroutine reads it.
type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}
func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// A unit sent WITHOUT the handle starts a context of its own, and says so. The
// stub once reported the conversation's handle back however it was asked, so a
// manager that forgot to send it looked exactly like one that did.
func TestAUnitWithoutTheHandleIsAFreshContextNotAContinuedOne(t *testing.T) {
	withHome(t)
	text := "# Direct task\n\nThe user sent this task:\n\n> echo hi\n\nYou are running headless.\n"
	first, _ := perform(unit{RunID: "r1", Convo: "c", PromptText: text})
	second, _ := perform(unit{RunID: "r2", Convo: "c", PromptText: text}) // no handle sent
	if second.RuntimeContextID == first.RuntimeContextID || second.Continuity != "new" {
		t.Fatalf("a unit with no handle must be a fresh context: first=%+v second=%+v", first, second)
	}
	third, _ := perform(unit{RunID: "r3", Convo: "c", RuntimeContextID: first.RuntimeContextID, PromptText: text})
	if third.RuntimeContextID != first.RuntimeContextID || third.Continuity != "continued" {
		t.Fatalf("a unit carrying the handle must continue it: %+v", third)
	}
}
