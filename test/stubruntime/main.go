// TEST STUB RUNTIME. NOT A RUNTIME. It runs no agent.
//
// A conforming client of the work contract — long-poll GET /work, report
// POST /work/done, exit 0 after the idle TTL — whose behaviour is SCRIPTED by
// the text of the input it is handed. It exists for the mechanisms an agent
// cannot be asked to exhibit on cue: a stale context handle, a crash that
// reports nothing, a stall past the idle TTL, a storage outage. Everything an
// agent CAN be asked to demonstrate is tested against the real runtime.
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
//	die             exit without reporting
//	stall           hold the unit past the idle TTL (never report)
//	storage-outage  report the context as unreachable — the breaker's input
//	calls           report two model turns and one MCP tool call, with a fixed result
//	hold <seconds>  keep the unit inflight that long (default 30), then report success saying
//	                how long it held — the window a lane needs to act on a run while it is
//	                still running
//	trace <marker>  succeed, result = "traced <marker>"; BEFORE reporting, posts one batch of
//	                three trace events (text, tool.start, tool.end, each carrying marker) to
//	                POST $CONTROL_URL/work/trace, naming the SAME convo/runId this unit itself
//	                carried — the one way only a REAL runtime pod (not the test process) can
//	                prove a trace batch travels the real wire (runtime-trace, system task 6.1).
//	                A fixed delay first gives a subscriber time to connect before anything is
//	                published — the hub (internal/foundation/tracehub) replays nothing.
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
//	read <path>     succeed; result names path and either its content (unchanged,
//	                never trimmed) or that it is missing — the same lane's way of
//	                proving a clone's LAYOUT (which path a repository landed at)
//	                and that a pod restart kept an uncommitted edit, again with
//	                no shell to `cat` or `test -e` with.
//
// Anything else is `echo`. Identical input, identical report: no clock, no
// randomness and no pod name reaches a result.
//
// Context is a FILE per handle under $HOME/.agentops-stub/contexts/, which is
// what makes the handle mean something: a handle whose file is absent is a
// LOST context, and the run is failed rather than continued — exactly the
// contract's promised-and-lost rule.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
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

type report struct {
	Convo            string     `json:"convo"`
	RunID            string     `json:"runId"`
	Status           string     `json:"status"`
	ExitCode         *int32     `json:"exitCode,omitempty"`
	RuntimeContextID string     `json:"runtimeContextId,omitempty"`
	Continuity       string     `json:"continuity,omitempty"`
	ContinuityReason string     `json:"continuityReason,omitempty"`
	Result           string     `json:"result,omitempty"`
	Turns            []turn     `json:"turns,omitempty"`
	ToolCalls        []toolCall `json:"toolCalls,omitempty"`
}

type turn struct {
	Model           string `json:"model"`
	TokensIn        int64  `json:"tokensIn"`
	TokensOut       int64  `json:"tokensOut"`
	CacheReadTokens int64  `json:"cacheReadTokens"`
	StopReason      string `json:"stopReason"`
}

type toolCall struct {
	Tool        string `json:"tool"`
	Server      string `json:"server,omitempty"`
	DurationMs  int64  `json:"durationMs"`
	ResultBytes int64  `json:"resultBytes"`
}

// scriptedCalls is what the `calls` directive reports: fixed, so identical
// input still gives an identical report.
var scriptedCalls = struct {
	turns []turn
	tools []toolCall
}{
	turns: []turn{
		{Model: "stub-model", TokensIn: 120, TokensOut: 12, CacheReadTokens: 0, StopReason: "tool_use"},
		{Model: "stub-model", TokensIn: 180, TokensOut: 30, CacheReadTokens: 110, StopReason: "end_turn"},
	},
	tools: []toolCall{{Tool: "mcp__stub__lookup", Server: "stub", DurationMs: 5, ResultBytes: 64}},
}

var directives = []string{"echo", "fail", "stale-context", "no-context", "die", "stall", "storage-outage", "calls", "hold", "wiring", "write", "read", "trace"}

// traceDelay is the fixed wait before a `trace` directive posts its batch —
// a deterministic head start for a subscriber to connect, never a retry
// loop, so this is not the flakiness go.md's "no time.Sleep to wait" rule
// forbids: nothing here waits on a CONDITION, it waits out a fixed window
// that must only ever be LONG ENOUGH, same posture as holdFor's own default.
// A var, not a const, solely so the unit tier can shrink it instead of
// paying the real delay (main_test.go's TestTraceDirectivePosts...).
var traceDelay = 5 * time.Second

// traceEventWire mirrors internal/conversations/contract/work.go's
// TraceEvent wire shape (Convo/RunID/Seq/Kind required, the rest optional) —
// re-declared here rather than imported, same as every other lib/contract
// client in this tree never imports the wire types it speaks (structure.md).
type traceEventWire struct {
	Convo      string `json:"convo"`
	RunID      string `json:"runId"`
	Seq        int    `json:"seq"`
	Kind       string `json:"kind"`
	Text       string `json:"text,omitempty"`
	ToolCallID string `json:"toolCallId,omitempty"`
	Tool       string `json:"tool,omitempty"`
	Arguments  string `json:"arguments,omitempty"`
	Output     string `json:"output,omitempty"`
}

type traceBatchWire struct {
	Events []traceEventWire `json:"events"`
}

// postTraceBatch sends one trace batch for convo/runID, naming marker on
// every event so a subscriber can tell this batch apart from another run's —
// a text event (thinking-like), then a paired tool.start/tool.end, covering
// every wire-level kind this lane needs to see arrive.
//
// A SINGLE attempt, never post()'s 5x/1s retry: tracing must never affect
// the run (design D7), and a retrying trace post would add up to 5 seconds
// ahead of the report below on nothing but a transient failure, the same
// cost RT-6 forbids a real runtime's trace sender from ever imposing.
func postTraceBatch(client *http.Client, control, convo, runID, marker string) error {
	const toolCallID = "stub-trace-1"
	batch := traceBatchWire{Events: []traceEventWire{
		{Convo: convo, RunID: runID, Seq: 1, Kind: "text", Text: "thinking about " + marker},
		{Convo: convo, RunID: runID, Seq: 2, Kind: "tool.start", ToolCallID: toolCallID, Tool: "stub-trace-tool", Arguments: marker},
		{Convo: convo, RunID: runID, Seq: 3, Kind: "tool.end", ToolCallID: toolCallID, Output: marker},
	}}
	b, _ := json.Marshal(batch)
	// control is this stub's own configured control-plane endpoint, never
	// external input.
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, control+"/work/trace", bytes.NewReader(b)) //nolint:gosec // control is the stub's own configured endpoint, not external input
	if err != nil {
		return fmt.Errorf("build trace request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req) //nolint:gosec // control is the stub's own configured endpoint, not external input
	if err != nil {
		return fmt.Errorf("post trace batch: %w", err)
	}
	defer resp.Body.Close()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return fmt.Errorf("drain trace response: %w", err)
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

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
		for _, d := range directives {
			if word == d {
				return d, strings.TrimSpace(rest)
			}
		}
	}
	return "echo", text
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
// is false when the behaviour is to report NOTHING (die, stall); the caller
// acts on those. Pure apart from the context files, so identical input gives
// an identical report.
func perform(u unit) (report, bool) {
	text := input(u)
	d, rest := directive(text)
	handle := u.RuntimeContextID
	if handle == "" {
		handle = u.ResumeSessionID
	}
	r := report{Convo: u.Convo, RunID: u.RunID, Status: "succeeded"}
	// die and stall report NOTHING, whatever handle came with the unit: the
	// directive is the script, and a lost-context report would be a report.
	if d == "die" || d == "stall" {
		return report{}, false
	}
	// A handle we were asked to continue that names nothing is a LOST context:
	// promised-and-lost fails the run. The stale-context directive is how a
	// test plants such a handle; the failure is on the NEXT unit.
	if handle != "" && !contextExists(handle) && d != "storage-outage" {
		code := int32(1)
		r.Status, r.ExitCode = "failed", &code
		r.Continuity, r.ContinuityReason = "unavailable", "the handle "+handle+" names no context in "+contextsDir()
		r.Result = resultPrefix + "context " + handle + " is gone; refusing to continue without it"
		return r, true
	}
	switch d {
	case "fail":
		code := int32(1)
		r.Status, r.ExitCode = "failed", &code
		r.Result = resultPrefix + "failed on request"
		r.Continuity = continuity(handle)
		r.RuntimeContextID = keep(u.Convo, u.RunID, handle)
	case "stale-context":
		r.Result = resultPrefix + "returned a handle that names nothing"
		r.RuntimeContextID = "stub-stale-" + u.Convo
		r.Continuity = continuity(handle)
	case "no-context":
		r.Result = resultPrefix + "no handle reported"
		r.Continuity = "new"
	case "storage-outage":
		code := int32(1)
		r.Status, r.ExitCode = "failed", &code
		r.Continuity, r.ContinuityReason = "unavailable", "context storage unreachable (stub storage-outage)"
		r.Result = resultPrefix + "context storage unreachable"
	case "calls":
		r.Result = resultPrefix + "made two model calls and one tool call"
		r.Continuity = continuity(handle)
		r.RuntimeContextID = keep(u.Convo, u.RunID, handle)
		r.Turns, r.ToolCalls = scriptedCalls.turns, scriptedCalls.tools
	case "hold":
		r.Result = resultPrefix + "held for " + holdFor(rest).String()
		r.Continuity = continuity(handle)
		r.RuntimeContextID = keep(u.Convo, u.RunID, handle)
	case "trace":
		// The actual POST happens in run(), after the fixed head-start delay —
		// perform stays pure apart from the context files, same reason hold's
		// own sleep lives in run() rather than here.
		r.Result = resultPrefix + "traced " + rest
		r.Continuity = continuity(handle)
		r.RuntimeContextID = keep(u.Convo, u.RunID, handle)
	case "wiring":
		logScopedShellNarrowing(u.AllowedTools)
		r.Result = resultPrefix + wiringReport(u)
		r.Continuity = continuity(handle)
		r.RuntimeContextID = keep(u.Convo, u.RunID, handle)
	case "write":
		path, content := splitWriteArgs(rest)
		if err := writeWorkspaceFile(path, content); err != nil {
			code := int32(1)
			r.Status, r.ExitCode = "failed", &code
			r.Result = resultPrefix + "write " + path + " failed: " + err.Error()
		} else {
			r.Result = resultPrefix + "wrote " + path
		}
		r.Continuity = continuity(handle)
		r.RuntimeContextID = keep(u.Convo, u.RunID, handle)
	case "read":
		path := strings.TrimSpace(rest)
		r.Result = resultPrefix + readWorkspaceFile(path)
		r.Continuity = continuity(handle)
		r.RuntimeContextID = keep(u.Convo, u.RunID, handle)
	default: // echo
		r.Result = resultPrefix + rest
		r.Continuity = continuity(handle)
		r.RuntimeContextID = keep(u.Convo, u.RunID, handle)
	}
	return r, true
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
// internal/runtimes/handler/mcpcompile) and returns its server keys, sorted. Absent env,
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
	control := strings.TrimSuffix(os.Getenv("CONTROL_URL"), "/")
	convo := os.Getenv("CONVO_ID")
	pod := os.Getenv("POD_NAME")
	ttlMin, _ := strconv.Atoi(os.Getenv("RUNTIME_IDLE_TTL_M"))
	if ttlMin <= 0 {
		ttlMin = 10
	}
	if control == "" || convo == "" {
		log.Fatal("[stub] CONTROL_URL and CONVO_ID are required")
	}
	// workspace/start echo WORKSPACE/START_DIR exactly as a real runtime's own
	// startup log does (runtimes/ollama, runtimes/pi) -- this stub never
	// resolves either itself; workspace-sync's init container populates
	// WORKSPACE and the manager sets START_DIR only when workingDir resolved
	// one (multi-repo-workspace), absent meaning "start in WORKSPACE".
	log.Printf("[stub] %s (convo=%s pod=%s ttl=%dm workspace=%s start=%s)",
		banner, convo, pod, ttlMin, os.Getenv("WORKSPACE"), startDirectory())
	if err := run(control, convo, pod, time.Duration(ttlMin)*time.Minute, os.Exit); err != nil {
		log.Fatalf("[stub] %v", err)
	}
}

// run is the contract loop. exit is injected so a test can observe `die`.
func run(control, convo, pod string, ttl time.Duration, exit func(int)) error {
	client := &http.Client{Timeout: 40 * time.Second}
	idleSince := time.Now()
	for {
		if time.Since(idleSince) > ttl {
			log.Printf("[stub] idle for %s, exiting 0", ttl)
			exit(0)
			return nil
		}
		resp, err := client.Get(fmt.Sprintf("%s/work?convo=%s&pod=%s&wait=25", control, convo, pod))
		if err != nil {
			log.Printf("[stub] poll: %v", err)
			time.Sleep(2 * time.Second)
			continue
		}
		if resp.StatusCode == http.StatusNoContent {
			resp.Body.Close()
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			log.Printf("[stub] poll: %d %s", resp.StatusCode, body)
			time.Sleep(2 * time.Second)
			continue
		}
		var u unit
		if err := json.Unmarshal(body, &u); err != nil {
			log.Printf("[stub] unit: %v", err)
			continue
		}
		idleSince = time.Now()
		d, _ := directive(input(u))
		log.Printf("[stub] run %s directive=%s context=%q", u.RunID, d, u.RuntimeContextID)
		r, ok := perform(u)
		if !ok {
			switch d {
			case "die":
				log.Printf("[stub] dying without reporting, as scripted")
				exit(3)
				return nil
			case "stall":
				log.Printf("[stub] stalling past the idle TTL, as scripted")
				time.Sleep(ttl + time.Minute)
				exit(0)
				return nil
			}
		}
		if ok && d == "hold" && r.Status == "succeeded" {
			_, rest := directive(input(u))
			time.Sleep(holdFor(rest))
		}
		// BEFORE reporting: the manager accepts a trace batch only for the
		// conversation's CURRENT INFLIGHT run (design D6), the same window
		// /work/done ends the instant it is called below.
		if ok && d == "trace" && r.Status == "succeeded" {
			_, rest := directive(input(u))
			time.Sleep(traceDelay)
			if err := postTraceBatch(client, control, u.Convo, u.RunID, rest); err != nil {
				log.Printf("[stub] trace post: %v", err)
			}
		}
		if err := post(client, control+"/work/done", r); err != nil {
			return fmt.Errorf("report %s: %w", u.RunID, err)
		}
		// The idle clock measures time WAITING for work, so it restarts when
		// the report lands. A `hold` longer than the TTL would otherwise end
		// the pod the moment it reported.
		idleSince = time.Now()
	}
}

func post(client *http.Client, url string, v any) error {
	b, _ := json.Marshal(v)
	for attempt := 0; attempt < 5; attempt++ {
		resp, err := client.Post(url, "application/json", bytes.NewReader(b))
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode < 300 {
				return nil
			}
			err = fmt.Errorf("status %d", resp.StatusCode)
		}
		log.Printf("[stub] report attempt %d: %v", attempt+1, err)
		time.Sleep(time.Second)
	}
	return fmt.Errorf("giving up")
}
