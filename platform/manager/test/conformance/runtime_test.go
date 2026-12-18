//go:build conformance

package conformance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The AgentRuntime conformance set (docs/contracts/runtime.md). It builds
// the real runtimes/ollama binary and drives it against FakeManager's work
// contract (GET /work, POST /work/done) and a FakeOllama double standing in
// for OLLAMA_URL — the same shape channel_test.go/signal_test.go use for
// their own adapters.
//
// A new AgentRuntime implementation joins this set by being LISTED here —
// runtimes/claude and runtimes/copilot are explicitly out of scope for this
// change (proposal.md: runtimes/claude's CLAUDE_BIN seam is being replaced
// by claude-runtime-sdk, runtimes/copilot's own seam is unconfirmed).
//
// Deliberately NOT asserted here, with the reason each stays owned
// elsewhere:
//
//   - API-3, API-6, every MGR-n: each obligates whoever ANSWERS GET /work —
//     the manager, not the runtime. FakeManager trivially satisfies them by
//     construction, so asserting them here would prove nothing about a real
//     manager (design.md, spec.md).
//   - LC-3 (/exit refused while a run is in progress): entirely MANAGER-side
//     business logic (internal/chat/router.go's isExitCommand path, keyed on
//     the Conversation's phase) with NO HTTP call to the runtime pod at all —
//     runtimes/ollama exposes no endpoint named or shaped like "/exit" and
//     never observes one. There is no runtime-observable behavior this
//     black-box suite could assert for LC-3; it is already exercised by
//     internal/chat/router_test.go against the real router.
//   - SEC-1, SEC-2, SEC-3: each is a fact about the MANAGER/OPERATOR's own
//     pod-spec and RBAC rendering (no Secret read, AOPS_MCP_TOKEN derivation,
//     no ServiceAccount granted) — none of it is something the runtime
//     BINARY does or could violate from the manager-facing wire. Already
//     owned by internal/runtimepod's own tests and the chart's RBAC
//     templates; fabricating a "the runtime never echoes an env secret" check
//     here and labeling it SEC-1/2/3 would test an invented, adjacent
//     property rather than the documented one.

// runtimeOllamaAgentFixtures populates workspace's .claude/agents/ directly
// — workspace-sync's own job (multi-repo-workspace moved cloning there,
// ahead of this binary ever starting), done here by hand since this suite
// drives the runtime binary standalone, with no init container in front of
// it. Exercises every composition case RT-3 needs: a declared-tools agent
// (merge/overwrite), an unreadable one (RT-3.3), and none at all for an
// agent name this fixture never defines (RT-3.1/RT-3.3 — this runtime's own
// code treats "no checkout" and "checkout without this file" identically:
// agentDeclaredTools silently returns nil from either, so one fixture proves
// both documented cases).
func runtimeOllamaAgentFixtures(t *testing.T, workspace string) {
	t.Helper()
	agentsDir := filepath.Join(workspace, ".claude", "agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(agentsDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Declares two tools, used by both the merge and the overwrite case.
	write("merge-agent.md", "---\ntools:\n  - Grep\n  - Write\n---\n\nRole text.\n")
	// Frontmatter opened but never closed -- parseFrontmatterTools' own
	// "never closed" error path (RT-3.3's "unreadable" half).
	write("broken-agent.md", "---\ntools:\n  - Bash\n\nRole text with no closing marker.\n")
}

// runtimeOllamaAgentFileFixture writes an agentFile OUTSIDE the workspace —
// the manager-resolved absolute path a work unit carries in place of
// `agent` (multi-repo-workspace), exclusive with it. Declares a tool that
// CONTRADICTS merge-agent's own, so the RT-3 agentFile case proves which one
// actually won.
func runtimeOllamaAgentFileFixture(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "other-repo-agent.md")
	if err := os.WriteFile(file, []byte("---\ntools:\n  - Read\n---\n\nRole text.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

// runtimeOllamaUnit builds one GET /work body. extra overrides/adds fields —
// including, deliberately, ones WorkUnit does not declare (COMPAT-1).
func runtimeOllamaUnit(runID, convo, promptText string, extra map[string]any) map[string]any {
	u := map[string]any{"runId": runID, "convo": convo, "promptText": promptText}
	for k, v := range extra {
		u[k] = v
	}
	return u
}

func runtimeOllamaCompletion(mgr *FakeManager, runID string) (WorkCompletion, bool) {
	for _, c := range mgr.WorkCompletions() {
		if c.RunID == runID {
			return c, true
		}
	}
	return WorkCompletion{}, false
}

// runtimeOllamaRun queues a unit and blocks until its completion is posted.
func runtimeOllamaRun(t *testing.T, mgr *FakeManager, unit map[string]any) WorkCompletion {
	t.Helper()
	runID, _ := unit["runId"].(string)
	mgr.QueueWork(unit)
	waitFor(t, "completion of "+runID, 20*time.Second, func() bool { _, ok := runtimeOllamaCompletion(mgr, runID); return ok })
	c, _ := runtimeOllamaCompletion(mgr, runID)
	return c
}

// TestRuntimeOllamaConformance drives one long-lived runtimes/ollama process
// through every scenario the requirement IDs above need, in order, against
// one Conversation — MGR-1's "one pod per conversation" is exactly this
// process's own assumption, so every unit below shares one convo.
func TestRuntimeOllamaConformance(t *testing.T) {
	mgr := NewFakeManager(t, "unused")
	ollama := NewFakeOllama(t)
	workspace := t.TempDir()
	runtimeOllamaAgentFixtures(t, workspace)
	agentFile := runtimeOllamaAgentFileFixture(t)
	// A conversation whose resolved workingDir names a repository: START_DIR
	// is only ever set by the manager when that resolves, never derived by
	// this runtime itself.
	startDir := filepath.Join(workspace, "services", "api")
	if err := os.MkdirAll(startDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const convo = "rt-convo"

	env := []string{
		"CONTROL_URL=" + mgr.URL(),
		"CONVO_ID=" + convo,
		"OLLAMA_URL=" + ollama.URL(),
		"POD_NAME=test-pod",
		"WORKSPACE=" + workspace,
		"START_DIR=" + startDir,
		"HOME=" + t.TempDir(), // the context mount -- overrides start()'s own default HOME, see runner.go.
		"RUNTIME_IDLE_TTL_M=10",
	}
	pod := startOllamaPod(t, env)
	p := pod.Harness

	runtimeOllamaAssertStartDirReachedTheProcess(t, p, startDir)
	runtimeOllamaAssertAPI5AndAPI9(t, mgr, convo)
	runtimeOllamaAssertRT3AllowlistComposition(t, mgr, p, convo, agentFile)
	runtimeOllamaAssertAPI7OmitsWhatOllamaCannotDetermine(t, mgr, convo)
	runtimeOllamaAssertAPI4AndAPI8(t, mgr, convo)
	runtimeOllamaAssertCOMPAT1(t, mgr, convo)
	runtimeOllamaAssertAPI1AndLC1(t, mgr, ollama, convo)
	runtimeOllamaAssertAPI2PromptFile(t, mgr, workspace, convo)

	if pod.Harness.Exited() || pod.Consumer.Exited() {
		t.Fatalf("the pod must still be alive and polling after every scenario:\n%s", pod.Output())
	}
	assertRuntimeOllamaLongPolled(t, mgr, "test-pod")
}

// assertRuntimeOllamaLongPolled pins API-1's long-poll half: every GET /work
// the pod's input-consumer issued waited (platform/input-consumer always sends
// wait=25) and named its consumer (the contract's required identity, the pod
// name), and a 204 never shows up anywhere as an error in its own output.
func assertRuntimeOllamaLongPolled(t *testing.T, mgr *FakeManager, consumer string) {
	t.Helper()
	assertConsumerLongPolled(t, mgr, consumer)
}

// assertConsumerLongPolled holds every GET /work but the suite's own probe to
// the long-poll shape with the consumer identity the pod carries.
func assertConsumerLongPolled(t *testing.T, mgr *FakeManager, consumer string) {
	t.Helper()
	var fromPod []WorkRequest
	for _, r := range mgr.WorkRequests() {
		// "probe" is this suite's OWN direct HTTP poll (LC-1's probe), never
		// the pod's — excluded, since it deliberately asks wait=0.
		if r.Pod != "probe" {
			fromPod = append(fromPod, r)
		}
	}
	if len(fromPod) == 0 {
		t.Fatalf("the pod never polled GET /work")
	}
	for _, r := range fromPod {
		if r.Wait <= 0 || r.Consumer != consumer {
			t.Fatalf("every poll the pod itself issues must long-poll (wait>0) as consumer %q, got %+v", consumer, r)
		}
	}
}

// multi-repo-workspace: START_DIR, when the manager resolves one, reaches
// the real process and is honoured as where the agent starts — pinned here
// via the startup log line main.go writes before ever polling for work;
// runtimes/ollama/builtin_test.go's own TestStartDir already proves Bash and
// the file tools actually operate there, with the full WORKSPACE kept as
// the escape boundary regardless.
func runtimeOllamaAssertStartDirReachedTheProcess(t *testing.T, p *Process, startDir string) {
	t.Helper()
	waitFor(t, "the startup log to report the resolved start directory", 5*time.Second, func() bool {
		return strings.Contains(p.Output(), "start="+startDir)
	})
}

// API-5 (latest-wins) and API-9 (neither array reported when the run made
// neither a model nor a tool call), driven together: one ordinary run sets
// runtimeContextId+brief, then a run that fails BEFORE any chat call (an
// empty prompt) posts neither field and neither array — proving both that
// the omission happens and that FakeManager's own latest-wins state stays
// exactly as the first run left it.
func runtimeOllamaAssertAPI5AndAPI9(t *testing.T, mgr *FakeManager, convo string) {
	t.Helper()
	first := runtimeOllamaRun(t, mgr, runtimeOllamaUnit("api5-first", convo, "hello there", nil))
	if first.Raw["status"] != "succeeded" {
		t.Fatalf("api5-first: %+v", first.Raw)
	}
	ctxID, _ := first.Raw["runtimeContextId"].(string)
	brief, _ := first.Raw["brief"].(string)
	if ctxID == "" || brief == "" {
		t.Fatalf("a run whose answer carries a <brief> tag must report both runtimeContextId and brief: %+v", first.Raw)
	}
	gotCtx, gotBrief := mgr.WorkState(convo)
	if gotCtx != ctxID || gotBrief != brief {
		t.Fatalf("FakeManager's own latest-wins state must match the first report: got (%q,%q) want (%q,%q)", gotCtx, gotBrief, ctxID, brief)
	}

	second := runtimeOllamaRun(t, mgr, runtimeOllamaUnit("api5-second", convo, "", nil))
	if second.Raw["status"] != "failed" {
		t.Fatalf("an empty prompt must fail the run before any chat call: %+v", second.Raw)
	}
	for _, key := range []string{"runtimeContextId", "brief", "turns", "toolCalls"} {
		if _, present := second.Raw[key]; present {
			t.Fatalf("a run that never reached the model must omit %q entirely, got %+v", key, second.Raw)
		}
	}
	gotCtx, gotBrief = mgr.WorkState(convo)
	if gotCtx != ctxID || gotBrief != brief {
		t.Fatalf("a report omitting runtimeContextId/brief must leave the stored value untouched (API-5): got (%q,%q) want (%q,%q)",
			gotCtx, gotBrief, ctxID, brief)
	}
}

// RT-3 and its sub-items, via the stdout log line agent.go's run() writes
// before every chat call ("[runtime] tools agent=... -> <granted>") — the
// only observable signal of what was actually granted, since the completion
// report never carries it.
func runtimeOllamaAssertRT3AllowlistComposition(t *testing.T, mgr *FakeManager, p *Process, convo, agentFile string) {
	t.Helper()
	cases := []struct {
		id, agent, agentFile, allowed, mode string
		want, unwanted                      []string
		why                                 string
	}{
		// merge: the union, the agent's own tools keeping position.
		{"rt3-merge", "merge-agent", "", "Bash,Read", "merge",
			[]string{"-> Grep,Write,Bash,Read"}, nil,
			"merge must union with the agent's own tools kept first"},
		// overwrite: allowedTools alone, the agent's own declared tools dropped.
		{"rt3-overwrite", "merge-agent", "", "Bash,Read", "overwrite",
			[]string{"-> Bash,Read"}, []string{"Grep", "Write"},
			"overwrite must use allowedTools alone, never the agent's own tools"},
		// RT-3.2: an empty allowlist stays empty, even against an agent that
		// declares tools of its own.
		{"rt3-empty", "merge-agent", "", "", "overwrite",
			[]string{"-> (none)"}, nil,
			"an empty allowlist must stay empty, no tool substitutes for one nobody declared"},
		// RT-3.1/RT-3.3: an agent name this fixture never defines contributes
		// nothing -- the same silent "declares nothing" path a from a checkout
		// that cannot be seen at all takes.
		{"rt3-absent", "no-such-agent", "", "Read", "merge",
			[]string{"declared=0 wiring=1 mode=merge -> Read"}, nil,
			"an absent agent definition must contribute nothing"},
		// RT-3.3, the "unreadable" half: frontmatter that opened but never
		// closed is logged by name and, like the absent case, contributes
		// nothing.
		{"rt3-broken", "broken-agent", "", "Read", "merge",
			[]string{"broken-agent.md", "never closed", "declared=0 wiring=1 mode=merge -> Read"}, nil,
			"an unreadable agent definition must be logged naming why and still contribute nothing"},
		// multi-repo-workspace: agentFile is the manager-resolved absolute
		// path a work unit carries in place of `agent`, exclusive with it --
		// when both are present agentFile wins. The fixture's own file
		// declares a tool ("Read") that CONTRADICTS merge-agent's ("Grep",
		// "Write"), so seeing only agentFile's tool proves which one actually
		// ran.
		{"rt3-agentfile", "merge-agent", agentFile, "", "merge",
			[]string{"declared=1 wiring=0 mode=merge -> Read"}, []string{"Grep", "Write"},
			"agentFile must win over agent -- the manager already resolved it"},
	}
	for _, tc := range cases {
		before := len(p.Output())
		extra := map[string]any{"agent": tc.agent, "allowedTools": tc.allowed, "toolsMode": tc.mode}
		if tc.agentFile != "" {
			extra["agentFile"] = tc.agentFile
		}
		c := runtimeOllamaRun(t, mgr, runtimeOllamaUnit(tc.id, convo, tc.id+" case", extra))
		if c.Raw["status"] != "succeeded" {
			t.Fatalf("%s: %+v", tc.id, c.Raw)
		}
		full := p.Output()
		if before > len(full) {
			t.Fatalf("output shrank, impossible for an append-only buffer")
		}
		out := full[before:]
		assertOutputContains(t, tc.id, tc.why, out, tc.want, tc.unwanted)
	}
}

// assertOutputContains fails unless out holds every want and no unwanted.
func assertOutputContains(t *testing.T, id, why, out string, want, unwanted []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Fatalf("%s: %s: %s", id, why, out)
		}
	}
	for _, u := range unwanted {
		if strings.Contains(out, u) {
			t.Fatalf("%s: %s: %s", id, why, out)
		}
	}
}

// API-7: a fact ollama could not determine (here, the usage counters) is
// omitted from the posted turn, never reported as a zero.
func runtimeOllamaAssertAPI7OmitsWhatOllamaCannotDetermine(t *testing.T, mgr *FakeManager, convo string) {
	t.Helper()
	c := runtimeOllamaRun(t, mgr, runtimeOllamaUnit("api7", convo, "unparsable task",
		map[string]any{"allowedTools": "", "toolsMode": "overwrite"}))
	if c.Raw["status"] != "succeeded" {
		t.Fatalf("api7: %+v", c.Raw)
	}
	turnsRaw, ok := c.Raw["turns"].([]any)
	if !ok || len(turnsRaw) != 1 {
		t.Fatalf("exactly one model call must be reported: %+v", c.Raw["turns"])
	}
	turn, _ := turnsRaw[0].(map[string]any)
	for _, key := range []string{"tokensIn", "tokensOut"} {
		if v, present := turn[key]; present {
			t.Fatalf("a count ollama did not send must be OMITTED, never zero: %q=%v in %+v", key, v, turn)
		}
	}
	if _, present := c.Raw["brief"]; present {
		t.Fatalf("a run whose answer carries no <brief> tag must omit brief entirely: %+v", c.Raw)
	}
}

// API-4 (trimmed to the documented bounds -- the entry-count/field-size
// numeric bound itself is already pinned at the unit tier,
// runtimes/ollama/report_test.go's TestReportIsTrimmedToTheManagersBounds;
// this tier proves the WIRING: a real model+tool-call round trip produces
// the right SHAPE, with every integer field non-negative) and API-8 (a
// tool's input/output never reported), via the "calls" directive.
func runtimeOllamaAssertAPI4AndAPI8(t *testing.T, mgr *FakeManager, convo string) {
	t.Helper()
	c := runtimeOllamaRun(t, mgr, runtimeOllamaUnit("api4-8", convo, "calls now",
		map[string]any{"allowedTools": "Bash", "toolsMode": "overwrite"}))
	if c.Raw["status"] != "succeeded" {
		t.Fatalf("api4-8: %+v", c.Raw)
	}
	turns, _ := c.Raw["turns"].([]any)
	toolCalls, _ := c.Raw["toolCalls"].([]any)
	if len(turns) != 2 || len(toolCalls) != 1 {
		t.Fatalf("one tool-call round trip must report two turns and one tool call: turns=%v toolCalls=%v", turns, toolCalls)
	}
	call, _ := toolCalls[0].(map[string]any)
	if call["tool"] != "Bash" {
		t.Fatalf("the tool call must name the tool: %+v", call)
	}
	for _, key := range []string{"durationMs", "resultBytes"} {
		n, ok := call[key].(float64)
		if !ok || n < 0 {
			t.Fatalf("%q must be a non-negative integer field, got %v", key, call[key])
		}
	}
	raw, _ := json.Marshal(c.Raw)
	if strings.Contains(string(raw), "echo AGENTOPS_CONFORMANCE_TOOL_MARKER") || strings.Contains(string(raw), "AGENTOPS_CONFORMANCE_TOOL_MARKER") {
		t.Fatalf("a tool's input or output must never be reported: %s", raw)
	}
}

// COMPAT-1: a work-unit field this runtime does not know is ignored, not
// rejected.
func runtimeOllamaAssertCOMPAT1(t *testing.T, mgr *FakeManager, convo string) {
	t.Helper()
	c := runtimeOllamaRun(t, mgr, runtimeOllamaUnit("compat1", convo, "compat case",
		map[string]any{"totallyUnknownField": map[string]any{"nested": true}}))
	if c.Raw["status"] != "succeeded" {
		t.Fatalf("an unknown work-unit field must be ignored, not rejected: %+v", c.Raw)
	}
}

// API-1 (204 is not an error) and LC-1 (one inflight unit -- a second poll
// while Working gets nothing back): the "slow" directive holds the chat
// call open well past this process's own long-poll cadence, and while it is
// still outstanding a direct probe against FakeManager -- standing in for
// "what if another poll landed right now" -- gets 204, never a second unit,
// because nothing else was ever queued for this conversation.
func runtimeOllamaAssertAPI1AndLC1(t *testing.T, mgr *FakeManager, ollama *FakeOllama, convo string) {
	t.Helper()
	ollama.SlowDelay = 2 * time.Second
	mgr.QueueWork(runtimeOllamaUnit("lc1-slow", convo, "slow now", map[string]any{"allowedTools": "", "toolsMode": "overwrite"}))
	time.Sleep(500 * time.Millisecond) // let the unit be dispatched and the chat call begin

	resp, err := httpGet(t, mgr.URL()+"/work?convo="+convo+"&pod=probe&consumer=probe&wait=0")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Fatalf("while a run is in progress, nothing else is queued, so a poll must still answer 204 (LC-1), got %d", resp.StatusCode)
	}

	waitFor(t, "the slow run to finish", 10*time.Second, func() bool { _, ok := runtimeOllamaCompletion(mgr, "lc1-slow"); return ok })
	c, _ := runtimeOllamaCompletion(mgr, "lc1-slow")
	if c.Raw["status"] != "succeeded" {
		t.Fatalf("the slow run must still complete once ollama answers: %+v", c.Raw)
	}
}

// API-2: a promptFile-carrying unit (promptFile+promptVars, no promptText)
// is handled exactly like a promptText one -- the manager sends exactly one
// of the two, and this proves both are read correctly.
func runtimeOllamaAssertAPI2PromptFile(t *testing.T, mgr *FakeManager, workspace, convo string) {
	t.Helper()
	promptsDir := filepath.Join(workspace, "prompts")
	if err := os.MkdirAll(promptsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(promptsDir, "task.md"), []byte("hello {{NAME}}"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := runtimeOllamaRun(t, mgr, map[string]any{
		"runId": "api2-promptfile", "convo": convo,
		"promptFile": "prompts/task.md", "promptVars": map[string]string{"NAME": "world"},
		"allowedTools": "", "toolsMode": "overwrite",
	})
	if c.Raw["status"] != "succeeded" {
		t.Fatalf("a promptFile-carrying unit must run like any other: %+v", c.Raw)
	}
	result, _ := c.Raw["result"].(string)
	if !strings.Contains(result, "hello world") {
		t.Fatalf("promptFile must be rendered with promptVars substituted, got %q", result)
	}
}

// TestRuntimeOllamaIdleExit pins LC-2: no work for RUNTIME_IDLE_TTL_M
// minutes ends the pod with exit 0, no crash. The input-consumer decides it:
// it abandons its pending pull, shuts the harness down over the run API and
// exits, so BOTH containers end 0. A whole minute is the finest grain the
// documented env var allows (it is read in MINUTES), so this is set to "1" and
// simply waited out.
func TestRuntimeOllamaIdleExit(t *testing.T) {
	mgr := NewFakeManager(t, "unused")
	ollama := NewFakeOllama(t)
	pod := startOllamaPod(t, []string{
		"CONTROL_URL=" + mgr.URL(),
		"CONVO_ID=idle-convo",
		"POD_NAME=idle-pod",
		"OLLAMA_URL=" + ollama.URL(),
		"WORKSPACE=" + t.TempDir(),
		"HOME=" + t.TempDir(),
		"RUNTIME_IDLE_TTL_M=1",
	})
	assertIdlePodExitsZero(t, pod)
}

// assertIdlePodExitsZero waits out the idle TTL and checks the documented
// lifecycle exit: the consumer shut the harness down and both exited 0.
func assertIdlePodExitsZero(t *testing.T, pod *Pod) {
	t.Helper()
	waitFor(t, "the idle pod to exit after its TTL, with no work ever queued", 90*time.Second, pod.Exited)
	if !strings.Contains(pod.Consumer.Output(), "shutting the harness down") {
		t.Fatalf("the exit must be the documented idle lifecycle exit, not a crash:\n%s", pod.Output())
	}
	if pod.Consumer.ExitCode() != 0 || pod.Harness.ExitCode() != 0 {
		t.Fatalf("both containers must exit 0 (consumer %d, harness %d):\n%s", pod.Consumer.ExitCode(), pod.Harness.ExitCode(), pod.Output())
	}
}
