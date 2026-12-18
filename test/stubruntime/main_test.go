package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	runtimehost "github.com/kostiantyn-matsebora/agent-ops-operator/runtimes/host/go"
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
	first := func(text string) runtimehost.Report {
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
	for _, d := range []string{"die", "stall", "harness-error", "ignore-cancel"} {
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

// Execute plays a unit the way the library calls it: a report for an ordinary
// directive, and for `die` the process exits without one.
func TestExecuteReportsARunAndDieExitsWithoutReporting(t *testing.T) {
	withHome(t)
	exited := make(chan int, 1)
	h := &harness{exit: func(code int) { exited <- code }}
	rep, err := h.Execute(context.Background(), unitJSON(t, "echo hi"))
	if err != nil || rep.Status != "succeeded" || rep.Result != "[stub] hi" {
		t.Fatalf("echo = %+v err=%v", rep, err)
	}
	if _, err := h.Execute(context.Background(), unitJSON(t, "die")); err == nil {
		t.Fatal("die must not return a report")
	}
	if code := <-exited; code != 3 {
		t.Fatalf("die must exit 3, got %d", code)
	}
}

func unitJSON(t *testing.T, task string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(unit{RunID: "r1", Convo: "c", PromptVars: map[string]string{"USER_TASK": task}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// A cancel ends `stall` and `hold`, and a harness error is an error, not a report.
func TestExecuteHonoursACancelAndReportsAHarnessError(t *testing.T) {
	withHome(t)
	h := &harness{exit: func(int) {}}
	for _, task := range []string{"stall", "hold 30"} {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		unit := unitJSON(t, task)
		go func() { _, err := h.Execute(ctx, unit); done <- err }()
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("%s: err = %v, want the cancel", task, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s did not stop on a cancel", task)
		}
	}
	if _, err := h.Execute(context.Background(), unitJSON(t, "harness-error")); err == nil || err.Error() != harnessErrorText {
		t.Fatalf("harness-error: err = %v", err)
	}
	if _, err := h.Execute(context.Background(), json.RawMessage(`[]`)); err == nil {
		t.Fatal("a unit that does not decode must be an error")
	}
}

// ignore-cancel is the opposite of stall and hold: a cancel must NOT stop it.
// Only the library's own forced exit, which this unit test does not drive,
// ends the run.
func TestIgnoreCancelDoesNotStopOnACancel(t *testing.T) {
	withHome(t)
	h := &harness{exit: func(int) {}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	unit := unitJSON(t, "ignore-cancel")
	// Never joined: ignore-cancel's own contract (above) means Execute cannot
	// return here, and nothing in Go can force it to. It blocks harmlessly
	// until the test binary exits, the same as the real harness would.
	go func() { _, err := h.Execute(ctx, unit); done <- err }()
	cancel()
	select {
	case err := <-done:
		t.Fatalf("ignore-cancel must not return on a cancel, got err = %v", err)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestBigReportIsOverTheBoundsForTheLibraryToTrim(t *testing.T) {
	withHome(t)
	r, ok := perform(unit{RunID: "r", Convo: "c", PromptVars: map[string]string{"USER_TASK": "big-report"}})
	if !ok || len(r.Result) <= runtimehost.MaxResult || len(r.Turns) <= runtimehost.MaxTurns {
		t.Fatalf("big-report must exceed the bounds: result=%d turns=%d", len(r.Result), len(r.Turns))
	}
	if trimmed := r.Trim(); len(trimmed.Result) > runtimehost.MaxResult || len(trimmed.Turns) > runtimehost.MaxTurns {
		t.Fatalf("the library must trim it: result=%d turns=%d", len(trimmed.Result), len(trimmed.Turns))
	}
}

func TestReadyWaitsForTheScriptedDelay(t *testing.T) {
	h := &harness{readyAt: time.Now().Add(time.Hour)}
	if err := h.Ready(context.Background()); !errors.Is(err, errNotReadyYet) {
		t.Fatalf("Ready before the delay = %v", err)
	}
	h.readyAt = time.Now().Add(-time.Second)
	if err := h.Ready(context.Background()); err != nil {
		t.Fatalf("Ready after the delay = %v", err)
	}
}

func TestHostOptionsAndDurations(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if opts, err := hostOptions(env(nil)); err != nil || len(opts) != 0 {
		t.Fatalf("no knob must add no option: %v %v", opts, err)
	}
	if opts, err := hostOptions(env(map[string]string{envCancelSettle: "50ms"})); err != nil || len(opts) != 1 {
		t.Fatalf("a settle knob must add one option: %v %v", opts, err)
	}
	for _, bad := range []string{"soon", "-1s"} {
		if _, err := hostOptions(env(map[string]string{envCancelSettle: bad})); err == nil {
			t.Fatalf("%q must be refused", bad)
		}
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
	// The input-consumer redesign replaced serve()'s own CONTROL-polling loop
	// with runtimehost.ListenAndServe, which blocks until a signal — no longer
	// something a unit test can launch and wait on the way the pre-redesign
	// TestMainLogsItsOwnStartupBanner did. logStartupBanner is the one line of
	// serve() this test can still reach directly: it alone writes the banner.
	t.Run("the startup banner names the workspace and start, defaulted to it, and never reads CONVO_ID", func(t *testing.T) {
		workspace := t.TempDir()
		// Set even though the banner must never read it (runtime-contract spec,
		// "CONVO_ID carries the conversation's identity": a harness has no
		// party to GET /work) -- proves the omission isn't just an absent env.
		t.Setenv("CONVO_ID", "convo-banner")
		t.Setenv("POD_NAME", "pod-banner")
		t.Setenv("WORKSPACE", workspace)
		t.Setenv("START_DIR", "")
		var buf bytes.Buffer
		log.SetOutput(&buf)
		t.Cleanup(func() { log.SetOutput(os.Stderr) })
		logStartupBanner()
		got := buf.String()
		if !strings.Contains(got, banner) || strings.Contains(got, "convo-banner") ||
			!strings.Contains(got, "pod=pod-banner") || !strings.Contains(got, "workspace="+workspace) ||
			!strings.Contains(got, "start="+workspace) {
			t.Fatalf("expected the startup banner naming the workspace (and start, defaulted to it) with no CONVO_ID, got %q", got)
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
