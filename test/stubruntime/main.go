// TEST STUB RUNTIME. NOT A RUNTIME. It runs no agent.
//
// A harness on the runtime-host library (runtimes/host/go, a local module reached by
// `replace`): it serves the run API and executes one unit at a time,
// and the input-consumer container does the manager protocol (claim, renew,
// time out, report, idle exit). Its behaviour is SCRIPTED by the text of the
// input it is handed. It exists for the mechanisms an agent
// cannot be asked to exhibit on cue: a stale context handle, a crash that
// reports nothing, a stall that holds until cancelled, a storage outage.
// Everything an agent CAN be asked to demonstrate is tested against the real
// runtime.
//
// It is built by the end-to-end pack only. .github/components.sh excludes test/,
// so no release publishes it; no chart default, sample or documented install
// references it; and it announces itself on every start and in every result.
//
// Directive vocabulary — the FIRST word of the task (USER_TASK, else the first
// line of the prompt that starts with one of these words):
//
//	echo            succeed, result = the input; mints/continues the context handle
//	fail            report a failed run
//	stale-context   succeed, returning a handle that names NOTHING
//	no-context      succeed, returning no handle at all
//	die             exit the process without reporting
//	stall           hold the unit until it is cancelled (never report)
//	storage-outage  report the context as unreachable — the breaker's input
//	calls           report two model turns and one MCP tool call, with a fixed result
//	hold <seconds>  keep the unit inflight that long (default 30), then report success saying
//	                how long it held — the window a lane needs to act on a run while it is
//	                still running
//	wiring          succeed; result names the wiring this unit actually carried — the
//	                composed allowedTools/toolsMode/agentFile/repoContext wire fields
//	                (dispatch.WorkUnit), the WORKSPACE/START_DIR env vars this pod actually
//	                started with (set by workspace-sync's init container, multi-repo-workspace
//	                — never cloned or resolved by this stub), and the MCP server keys found in
//	                the file MCP_CONFIG names, i.e. what the pod actually mounts. A scoped shell
//	                pattern ("Bash(...)") is logged as a narrowing. This mirrors, rather than
//	                replicates, runtimes/pi's own vocabulary.js: the per-tool mapping and real
//	                MCP reachability are pinned at the unit and conformance tiers already
//	                (runtimes/pi's own tests, platform/manager/test/conformance/runtimepi_test.go);
//	                this directive proves only that the WIRING the manager composed reaches
//	                the pod — the one fact only a real cluster can show. repoContext is the
//	                same: the vendor-side suppression (member-shared-workspace, RT-5) is pinned
//	                at each runtime's own unit tier, never re-proven here.
//	write <path> <content>
//	                succeed; writes content (everything after the first space) to
//	                path, relative to WORKSPACE — multi-repo-workspace's own
//	                system-pack lane uses this to plant an UNCOMMITTED edit in a
//	                real clone, since this image holds no shell to do it any
//	                other way (distroless, gcr.io/distroless/static).
//	harness-error   the harness itself fails: Execute returns an error, so the
//	                run reads failed with the reason harness-error and no report
//	ignore-cancel   hold the unit and ignore a cancel, so the library ends the
//	                process after its cancel settle
//	big-report      succeed with a report over the published bounds, which the
//	                library trims once
//	read <path>     succeed; result names path and either its content (unchanged,
//	                never trimmed) or that it is missing — the same lane's way of
//	                proving a clone's LAYOUT (which path a repository landed at)
//	                and that a pod restart kept an uncommitted edit, again with
//	                no shell to `cat` or `test -e` with.
//
// Anything else is `echo`. Identical input, identical report: no clock, no
// randomness and no pod name reaches a result.
//
// Two test-only knobs shape the run API for the run API conformance suite
// (platform/manager/test/conformance/runapi_test.go), unset in every pod:
// STUB_READY_DELAY (a Go duration) holds GET /ready at 503 for that long, and
// STUB_CANCEL_SETTLE (a Go duration) replaces the library's cancel settle.
//
// Context is a FILE per handle under $HOME/.agentops-stub/contexts/, which is
// what makes the handle mean something: a handle whose file is absent is a
// LOST context, and the run is failed rather than continued — exactly the
// contract's promised-and-lost rule.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	runtimehost "github.com/kostiantyn-matsebora/agent-ops-operator/runtimes/host/go"
)

const banner = "TEST STUB RUNTIME — not an agent runtime; its presence in a real deployment is a misconfiguration"

// resultPrefix marks every result so a stub answer can never be mistaken for
// an agent's in a transcript.
const resultPrefix = "[stub] "

type unit struct {
	RunID            string            `json:"runId"`
	Convo            string            `json:"convo"`
	RuntimeContextID string            `json:"runtimeContextId,omitempty"`
	ResumeSessionID  string            `json:"resumeSessionId,omitempty"`
	PromptText       string            `json:"promptText,omitempty"`
	PromptFile       string            `json:"promptFile,omitempty"`
	PromptVars       map[string]string `json:"promptVars,omitempty"`
	// AllowedTools and ToolsMode carry dispatch.WorkUnit's own wire fields —
	// the wiring's half of the tool allowlist. Decoded only so the `wiring`
	// directive can echo them back; every other directive ignores both, so
	// decoding them costs no existing directive anything.
	AllowedTools string `json:"allowedTools,omitempty"`
	ToolsMode    string `json:"toolsMode,omitempty"`
	// AgentFile carries dispatch.WorkUnit's own field: the manager-resolved
	// absolute path of an agent definition, exclusive with a would-be `agent`
	// field this stub has never read (multi-repo-workspace). Decoded only so
	// the `wiring` directive can echo it back.
	AgentFile string `json:"agentFile,omitempty"`
	// RepoContext carries dispatch.WorkUnit's own field (member-shared-workspace):
	// "omit" when the conversation's wiring asks the runtime to load none of
	// the repository context, absent otherwise (reads as "load"). This stub
	// never loads repository context either way — it has none to load — so
	// decoding it is only so the `wiring` directive can echo back what the
	// MANAGER actually composed onto this unit, which is the one fact only a
	// real cluster can show; the vendor-side suppression itself is pinned at
	// each runtime's own unit tier.
	RepoContext string `json:"repoContext,omitempty"`
}

// scriptedCalls is what the `calls` directive reports: fixed, so identical
// input still gives an identical report.
//
//nolint:gochecknoglobals // immutable lookup table, read-only after init
var scriptedCalls = struct {
	turns []runtimehost.TurnReport
	tools []runtimehost.ToolCallReport
}{
	turns: []runtimehost.TurnReport{
		{Model: "stub-model", TokensIn: ptr(120), TokensOut: ptr(12), StopReason: "tool_use"},
		{Model: "stub-model", TokensIn: ptr(180), TokensOut: ptr(30), StopReason: "end_turn"},
	},
	tools: []runtimehost.ToolCallReport{{Tool: "mcp__stub__lookup", Server: "stub", DurationMs: ptr(5), ResultBytes: ptr(64)}},
}

func ptr(n int64) *int64 { return &n }

// input extracts the task text a unit carries: USER_TASK when the manager
// left rendering to the runtime; else the task the manager's own template
// quotes as a `> …` blockquote; else the whole prompt.
func input(u unit) string {
	if t := strings.TrimSpace(u.PromptVars["USER_TASK"]); t != "" {
		return t
	}
	var quoted []string
	for _, line := range strings.Split(u.PromptText, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, ">") {
			quoted = append(quoted, strings.TrimSpace(strings.TrimLeft(line, "> ")))
		} else if len(quoted) > 0 {
			break
		}
	}
	if len(quoted) > 0 {
		return strings.TrimSpace(strings.Join(quoted, "\n"))
	}
	return strings.TrimSpace(u.PromptText)
}

// directive picks the behaviour: the first word of the task if it is one of
// the vocabulary, else the first LINE of the task that starts with one, else
// echo of the whole task.
func directive(text string) (string, string) {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		word, rest, _ := strings.Cut(line, " ")
		if isDirective(word) {
			return word, strings.TrimSpace(rest)
		}
	}
	return "echo", text
}

// isDirective reports whether word is part of the vocabulary: a directive that
// reports, or one of the four that end the run without a report.
func isDirective(word string) bool {
	_, reports := scriptTable[word]
	return reports || endsWithoutReport(word)
}

// endsWithoutReport is true for the directives that end the run with no
// completion Report (no telemetry, no result), whatever handle came with the
// unit: the directive is the script, and a lost-context report would be a
// report. "die" and "ignore-cancel" leave the manager with nothing at all
// until a crash-restart or a cancel settle. "harness-error" differs: the
// library still tells the manager promptly, over /work/failed with reason
// harness-error, just with no Report object to carry.
func endsWithoutReport(d string) bool {
	switch d {
	case "die", "stall", "harness-error", "ignore-cancel":
		return true
	}
	return false
}

// handleFor is the deterministic context handle for a conversation.
func handleFor(convo string) string { return "stub-ctx-" + convo }

// startDirectory is START_DIR when the manager resolved one from a
// conversation's workingDir, else WORKSPACE itself (multi-repo-workspace) --
// this stub only echoes it, never derives or resolves either.
func startDirectory() string {
	if s := os.Getenv("START_DIR"); s != "" {
		return s
	}
	return os.Getenv("WORKSPACE")
}

func contextsDir() string {
	home := os.Getenv("HOME")
	if home == "" {
		home = "/data/context"
	}
	return filepath.Join(home, ".agentops-stub", "contexts")
}

func contextExists(handle string) bool {
	_, err := os.Stat(filepath.Join(contextsDir(), handle))
	return err == nil
}

func touchContext(handle string) error {
	if err := os.MkdirAll(contextsDir(), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(contextsDir(), handle), []byte(handle+"\n"), 0o644)
}

// perform decides the report for one unit. It returns (report, ok) where ok
// is false when the behaviour is to report NOTHING (die, stall and the
// directives that end the run another way); the caller acts on those. Pure
// apart from the context files, so identical input gives an identical report.
func perform(u unit) (runtimehost.Report, bool) {
	d, rest := directive(input(u))
	if endsWithoutReport(d) {
		return runtimehost.Report{}, false
	}
	handle := u.RuntimeContextID
	if handle == "" {
		handle = u.ResumeSessionID
	}
	// A handle we were asked to continue that names nothing is a LOST context:
	// promised-and-lost fails the run. The stale-context directive is how a
	// test plants such a handle; the failure is on the NEXT unit.
	if handle != "" && !contextExists(handle) && d != "storage-outage" {
		return lostContext(handle), true
	}
	script, ok := scriptTable[d]
	if !ok { // echo of the whole task
		script = scriptTable["echo"]
	}
	return script(call{u: u, rest: rest, handle: handle}), true
}

// call is one unit being scripted: the unit, what followed the directive, and
// the context handle the unit carried.
type call struct {
	u            unit
	rest, handle string
}

// kept is the ordinary success: the result with the stub prefix, the context
// continued or minted.
func (c call) kept(result string) runtimehost.Report {
	return runtimehost.Report{
		Status: "succeeded", Result: resultPrefix + result,
		Continuity: continuity(c.handle), RuntimeContextID: keep(c.u.Convo, c.u.RunID, c.handle),
	}
}

// failedWith turns r into a failed run with exit code 1.
func failedWith(r runtimehost.Report) runtimehost.Report {
	code := int32(1)
	r.Status, r.ExitCode = "failed", &code
	return r
}

func lostContext(handle string) runtimehost.Report {
	return failedWith(runtimehost.Report{
		Continuity: "unavailable", ContinuityReason: "the handle " + handle + " names no context in " + contextsDir(),
		Result: resultPrefix + "context " + handle + " is gone; refusing to continue without it",
	})
}

// scriptTable maps every directive that reports to the report it gives,
// built once rather than on every lookup.
//
//nolint:gochecknoglobals // immutable lookup table, read-only after init, same pattern as scriptedCalls above
var scriptTable = map[string]func(call) runtimehost.Report{
	"echo": func(c call) runtimehost.Report { return c.kept(c.rest) },
	"fail": func(c call) runtimehost.Report { return failedWith(c.kept("failed on request")) },
	"stale-context": func(c call) runtimehost.Report {
		return runtimehost.Report{
			Status: "succeeded", Result: resultPrefix + "returned a handle that names nothing",
			RuntimeContextID: "stub-stale-" + c.u.Convo, Continuity: continuity(c.handle),
		}
	},
	"no-context": func(call) runtimehost.Report {
		return runtimehost.Report{Status: "succeeded", Result: resultPrefix + "no handle reported", Continuity: "new"}
	},
	"storage-outage": func(call) runtimehost.Report {
		return failedWith(runtimehost.Report{
			Continuity: "unavailable", ContinuityReason: "context storage unreachable (stub storage-outage)",
			Result: resultPrefix + "context storage unreachable",
		})
	},
	"calls": func(c call) runtimehost.Report {
		r := c.kept("made two model calls and one tool call")
		r.Turns, r.ToolCalls = scriptedCalls.turns, scriptedCalls.tools
		return r
	},
	"big-report": func(c call) runtimehost.Report {
		r := c.kept(strings.Repeat("x", runtimehost.MaxResult*2))
		r.Turns = make([]runtimehost.TurnReport, runtimehost.MaxTurns+50)
		return r
	},
	"hold": func(c call) runtimehost.Report { return c.kept("held for " + holdFor(c.rest).String()) },
	"wiring": func(c call) runtimehost.Report {
		logScopedShellNarrowing(c.u.AllowedTools)
		return c.kept(wiringReport(c.u))
	},
	"write": writeScript,
	"read":  func(c call) runtimehost.Report { return c.kept(readWorkspaceFile(strings.TrimSpace(c.rest))) },
}

func writeScript(c call) runtimehost.Report {
	path, content := splitWriteArgs(c.rest)
	if err := writeWorkspaceFile(path, content); err != nil {
		return failedWith(c.kept("write " + path + " failed: " + err.Error()))
	}
	return c.kept("wrote " + path)
}

// holdFor reads the seconds a `hold` directive was given, 30 when none or not
// a positive number, so a bare `hold` is a usable script.
func holdFor(rest string) time.Duration {
	word, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
	if n, err := strconv.Atoi(word); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return 30 * time.Second
}

func continuity(handle string) string {
	if handle == "" {
		return "new"
	}
	return "continued"
}

// keep continues the given handle or mints the conversation's own, writing
// the file that makes it real.
//
// A unit that arrives WITHOUT a handle mints a context of its own, named for
// the run — a new one for every fresh start, as a real runtime does when it is
// asked to start fresh. The stub once handed back the same conversation-derived
// handle however it was asked, which made it impossible for any test to notice
// a manager that failed to send the handle: the lost context looked exactly
// like a continued one.
func keep(convo, runID, handle string) string {
	if handle == "" {
		handle = handleFor(convo) + "-" + runID
	}
	if err := touchContext(handle); err != nil {
		log.Printf("[stub] cannot write context %s: %v", handle, err)
	}
	return handle
}

// wiringReport renders what this unit's own wiring fields carried, plus the
// WORKSPACE/START_DIR this pod actually started with, in a fixed, greppable
// shape — never omitting a section, so a test can assert an empty
// allowlist/MCP/agentFile set as confidently as a populated one. WORKSPACE
// and START_DIR are read here, not cached at startup, so a test can see them
// exactly as this unit's own run observed them.
func wiringReport(u unit) string {
	return "wiring allowedTools=[" + u.AllowedTools + "] toolsMode=[" + u.ToolsMode + "] agentFile=[" + u.AgentFile +
		"] workspace=[" + os.Getenv("WORKSPACE") + "] startDir=[" + os.Getenv("START_DIR") +
		"] mcp=[" + strings.Join(mcpServerKeys(), ",") + "] repoContext=[" + u.RepoContext + "]"
}

// mcpServerKeys reads the file MCP_CONFIG names (the manager's own compiled
// mcp.json, mounted exactly as a real runtime reads it — see
// internal/mcpcompile) and returns its server keys, sorted. Absent env,
// unreadable file or unparseable JSON all report no keys rather than
// failing the run: a missing MCP binding is itself a fact worth reporting,
// not a reason to crash.
func mcpServerKeys() []string {
	path := os.Getenv("MCP_CONFIG")
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc struct {
		McpServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return nil
	}
	keys := make([]string, 0, len(doc.McpServers))
	for k := range doc.McpServers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// splitWriteArgs splits a `write` directive's remainder on its first space:
// the path, then everything after it verbatim as the content (which may
// itself contain spaces). A bare path with no content writes an empty file.
func splitWriteArgs(rest string) (path, content string) {
	path, content, _ = strings.Cut(strings.TrimSpace(rest), " ")
	return path, content
}

// writeWorkspaceFile writes content to path, relative to WORKSPACE, creating
// any missing parent directories — the two-or-more-repository layout
// (multi-repo-workspace design D3) nests a repository's files one directory
// down, and this must reach that path exactly as a real editor would.
func writeWorkspaceFile(path, content string) error {
	full := filepath.Join(os.Getenv("WORKSPACE"), path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	return os.WriteFile(full, []byte(content), 0o644)
}

// readWorkspaceFile renders a `read` directive's result: the file's content,
// UNCHANGED (not trimmed — an uncommitted edit's exact bytes are the point),
// or that path is missing. Never an error on a missing file: a layout
// assertion needs "absent" to be as confident an answer as "present".
func readWorkspaceFile(path string) string {
	data, err := os.ReadFile(filepath.Join(os.Getenv("WORKSPACE"), path))
	if err != nil {
		return "read " + path + " missing"
	}
	return "read " + path + " content=[" + string(data) + "]"
}

// logScopedShellNarrowing logs every scoped shell pattern ("Bash(...)") the
// wiring granted. It is a STAND-IN for runtimes/pi's own vocabulary.js
// (design D2, task 2.5), which does the real per-tool mapping and logs the
// same narrowing from inside the actual runtime image — not exercised here,
// since this lane runs the stub. What this proves instead is that the
// composed allowedTools string the manager hands a runtime pod never
// upgrades a scoped pattern into a bare "Bash" grant, which is the MANAGER's
// own obligation and is provable without the real image.
func logScopedShellNarrowing(allowedTools string) {
	for _, tok := range strings.Split(allowedTools, ",") {
		tok = strings.TrimSpace(tok)
		if strings.HasPrefix(tok, "Bash(") {
			log.Printf("[stub] scoped shell pattern %q grants no built-in shell, narrowed", tok)
		}
	}
}

func main() {
	if err := serve(); err != nil {
		log.Fatalf("[stub] %v", err)
	}
}

// logStartupBanner echoes WORKSPACE/START_DIR exactly as a real runtime's own
// startup log does (runtimes/ollama, runtimes/pi) -- this stub never resolves
// either itself; workspace-sync's init container populates WORKSPACE and the
// manager sets START_DIR only when workingDir resolved one
// (multi-repo-workspace), absent meaning "start in WORKSPACE". It never reads
// CONVO_ID: the harness has no party to GET /work (runtime-contract spec,
// "CONVO_ID carries the conversation's identity").
func logStartupBanner() {
	//nolint:gosec // G706: the values are the pod builder's own environment, never a client's input
	log.Printf("[stub] %s (pod=%s workspace=%s start=%s)",
		banner, os.Getenv("POD_NAME"), os.Getenv("WORKSPACE"), startDirectory())
}

// serve runs the run API until the process is told to stop.
func serve() error {
	logStartupBanner()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	opts, err := hostOptions(os.Getenv)
	if err != nil {
		return err
	}
	h := &harness{exit: os.Exit}
	delay, _, err := envDuration(os.Getenv, envReadyDelay)
	if err != nil {
		return err
	}
	if delay > 0 {
		h.readyAt = time.Now().Add(delay)
	}
	return runtimehost.New(h, opts...).ListenAndServe(ctx, runtimehost.AddrFromEnv())
}

// The test-only knobs of the run API conformance suite.
const (
	envReadyDelay    = "STUB_READY_DELAY"
	envCancelSettle  = "STUB_CANCEL_SETTLE"
	harnessErrorText = "scripted harness error"
)

// envDuration reads a Go duration from name. ok is false when unset, telling
// an explicit zero apart from no value at all.
func envDuration(getenv func(string) string, name string) (d time.Duration, ok bool, err error) {
	raw := getenv(name)
	if raw == "" {
		return 0, false, nil
	}
	d, err = time.ParseDuration(raw)
	if err != nil || d < 0 {
		return 0, false, fmt.Errorf("%s %q is not a non-negative duration", name, raw)
	}
	return d, true, nil
}

// hostOptions are the library options the environment asks for.
func hostOptions(getenv func(string) string) ([]runtimehost.Option, error) {
	settle, ok, err := envDuration(getenv, envCancelSettle)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return []runtimehost.Option{runtimehost.WithCancelSettle(settle)}, nil
}

// harness is the stub's runtimehost.Harness. exit is injected so a test can
// observe `die`.
type harness struct {
	readyAt time.Time
	exit    func(int)
}

var errNotReadyYet = errors.New("the stub's scripted ready delay has not passed")

// Ready is nil once the scripted ready delay (none by default) has passed.
func (h *harness) Ready(context.Context) error {
	if time.Now().Before(h.readyAt) {
		return errNotReadyYet
	}
	return nil
}

// Execute plays one unit. A cancel is honoured everywhere except `ignore-cancel`.
func (h *harness) Execute(ctx context.Context, raw json.RawMessage) (runtimehost.Report, error) {
	var u unit
	if err := json.Unmarshal(raw, &u); err != nil {
		return runtimehost.Report{}, fmt.Errorf("decode work unit: %w", err)
	}
	d, rest := directive(input(u))
	log.Printf("[stub] run %s directive=%s context=%q", u.RunID, d, u.RuntimeContextID)
	switch d {
	case "die":
		log.Printf("[stub] dying without reporting, as scripted")
		h.exit(3)
		return runtimehost.Report{}, errors.New("the stub died as scripted")
	case "stall":
		log.Printf("[stub] stalling until cancelled, as scripted")
		<-ctx.Done()
		return runtimehost.Report{}, fmt.Errorf("stalled run ended: %w", ctx.Err())
	case "harness-error":
		return runtimehost.Report{}, errors.New(harnessErrorText)
	case "ignore-cancel":
		log.Printf("[stub] holding the unit and ignoring any cancel, as scripted")
		select {} // never returns: only the library's exit ends it
	}
	return performAndHold(ctx, u, d, rest)
}

// performAndHold runs perform and, for the "hold" directive, keeps the run
// open past a succeeded report for as long as scripted or until cancelled.
func performAndHold(ctx context.Context, u unit, d, rest string) (runtimehost.Report, error) {
	r, ok := perform(u)
	if !ok {
		// endsWithoutReport named a directive Execute's switch does not also
		// end, which perform() has already decided reports nothing — a
		// fixture bug, never a scripted outcome a test meant to see.
		panic(fmt.Sprintf("stub: directive %q reports nothing but Execute does not end it", d))
	}
	if d == "hold" && r.Status == "succeeded" {
		select {
		case <-time.After(holdFor(rest)):
		case <-ctx.Done():
			return runtimehost.Report{}, fmt.Errorf("held run ended: %w", ctx.Err())
		}
	}
	return r, nil
}
