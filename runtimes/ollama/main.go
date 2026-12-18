// agentops ollama agent runtime — a harness on the shared runtime-host
// library, with the RUNTIME as the agent: the agent loop, tool dispatch, the
// transcript and the context handle are all this process's. Ollama is called
// only to produce the next message.
//
// The library serves the run API on RUN_API_ADDR (default 127.0.0.1:8090)
// and calls Execute once per work unit. The input-consumer container owns
// the queue protocol: claiming, renewing, the run timeout, the idle exit and
// reporting. This process never polls, heartbeats or talks to the manager.
//
// multi-repo-workspace moved cloning into the `workspace-sync` init
// container, ahead of this process ever starting — this runtime holds no
// git credential and runs no clone/fetch of its own. It reads WORKSPACE
// (always set) and START_DIR (set only when the conversation's workingDir
// resolves), and a work unit's AgentFile (an absolute path, exclusive with
// Agent) names the definition to read instead of resolving Agent under
// WORKSPACE itself.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	runtimehost "github.com/kostiantyn-matsebora/agent-ops-operator/runtimes/host/go"
)

const version = "0.1.0"

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func envInt(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}
	return def
}

func logf(format string, a ...any) { fmt.Fprintf(os.Stdout, format+"\n", a...) }

// runUnit builds this unit's own registry and runs it. The workspace itself
// is no longer this process's concern: workspace-sync populates it before
// this pod ever starts.
func runUnit(ctx context.Context, builtins Builtins, mcpc *MCPClient, agent *Agent, unit WorkUnit, logf func(string, ...any)) RunResult {
	// A registry PER UNIT: the built-ins, plus whatever the MCP servers list
	// now that the proxy has seen this unit's grants.
	agent.Registry = NewRegistry()
	builtins.Register(agent.Registry)
	mcpc.ListTools(ctx, agent.Registry, logf)
	return agent.Run(ctx, unit)
}

// harness is this runtime's runtimehost.Harness: it runs one unit at a time
// through the agent loop and keeps the model client, the MCP connections and
// the context store across units.
type harness struct {
	ollama   *Ollama
	builtins Builtins
	mcpc     *MCPClient
	agent    *Agent
}

// Ready is nil at once: the context store is a directory the agent reads per
// unit, and an unreachable one is a continuity failure the run reports.
func (h *harness) Ready(context.Context) error { return nil }

// Execute runs one work unit. A unit that does not decode is an error, an
// agent that ran and failed is a Report with status failed.
func (h *harness) Execute(ctx context.Context, raw json.RawMessage) (runtimehost.Report, error) {
	var unit WorkUnit
	if err := json.Unmarshal(raw, &unit); err != nil {
		return runtimehost.Report{}, fmt.Errorf("decode work unit: %w", err)
	}
	if info, err := h.ollama.Check(ctx); err == nil {
		h.agent.ModelCanCallTools = info.Tools || !info.Present
		h.agent.Model = h.ollama.Model
	}
	res := runUnit(ctx, h.builtins, h.mcpc, h.agent, unit, logf)
	fmt.Fprintf(os.Stdout, "\n=== RESULT (%s) ===\n%s\n", res.Status, res.Result)
	return res, nil
}

// logStartupCheck says what the first look at the Ollama endpoint found.
func logStartupCheck(o *Ollama, info ModelInfo, err error, configured string) {
	switch {
	case err != nil:
		logf("[runtime] startup check: endpoint=%s FAILED: %v — runs will fail until it answers", o.URL, err)
	case o.Model == "":
		logf("[runtime] startup check: endpoint=%s ok, NO MODEL CONFIGURED and the server lists %d — set OLLAMA_MODEL (ollama.model) to one of: %v", o.URL, len(info.Models), info.Models)
	case !info.Present:
		logf("[runtime] startup check: endpoint=%s ok, model=%s NOT PRESENT — pull it on the server; runs will fail naming it", o.URL, configured)
	default:
		logf("[runtime] startup check: endpoint=%s ok, model=%s present, tools=%v%s", o.URL, o.Model, info.Tools,
			map[bool]string{true: " (the server's only model, chosen because OLLAMA_MODEL is unset)", false: ""}[configured == ""])
	}
}

// newHarness builds the harness from the environment. The caller closes the
// MCP client it holds, through the returned func.
func newHarness(ctx context.Context) (*harness, func(), error) {
	ollamaURL := os.Getenv("OLLAMA_URL")
	if ollamaURL == "" {
		return nil, nil, errors.New("required environment missing: OLLAMA_URL")
	}
	model := os.Getenv("OLLAMA_MODEL")
	workspace := env("WORKSPACE", "/workspace")
	// startDir is only ever set by the manager when the conversation's
	// workingDir resolves — absent means start in workspace itself.
	startDir := os.Getenv("START_DIR")
	home := env("HOME", "/data/context")
	numCtx := envInt("OLLAMA_NUM_CTX", 8192)
	chatTimeout := time.Duration(envInt("OLLAMA_TIMEOUT_S", 600)) * time.Second

	ollama := &Ollama{URL: ollamaURL, Model: model, NumCtx: numCtx, NumPredict: envInt("OLLAMA_NUM_PREDICT", 0), KeepAlive: os.Getenv("OLLAMA_KEEP_ALIVE"), HTTP: newHTTPClient(chatTimeout)}

	startDisplay := startDir
	if startDisplay == "" {
		startDisplay = workspace
	}
	logf("[runtime] ollama runtime %s — pod=%s workspace=%s start=%s model=%s endpoint=%s num_ctx=%d",
		version, os.Getenv("POD_NAME"), workspace, startDisplay, model, ollamaURL, numCtx)
	info, err := ollama.Check(ctx)
	logStartupCheck(ollama, info, err, model)

	builtins := Builtins{Workspace: workspace, StartDir: startDir, OutputMax: envInt("TOOL_OUTPUT_MAX", 64*1024),
		BashTimeout: time.Duration(envInt("BASH_TIMEOUT_S", 120)) * time.Second}
	cfg, cfgErr := readMCPConfig(env("MCP_CONFIG", "/etc/agentops/mcp.json"))
	if cfgErr != nil {
		logf("[mcp] config: %v — no MCP tools this pod", cfgErr)
	}
	mcpc := &MCPClient{CallTimeout: 2 * time.Minute}
	mcpc.Connect(ctx, cfg, logf)

	agent := &Agent{Chat: ollama, Workspace: workspace, NumCtx: numCtx, Model: ollama.Model,
		ModelCanCallTools: info.Tools || err != nil || !info.Present, // unknown is not "cannot"
		Store:             &ContextStore{Dir: filepath.Join(home, ".agentops", "contexts"), Sleep: time.Sleep},
		Out:               os.Stdout, Logf: logf}
	return &harness{ollama: ollama, builtins: builtins, mcpc: mcpc, agent: agent}, mcpc.Close, nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	os.Exit(serve(ctx, stop))
}

// serve runs the harness behind the run API until ctx ends and returns the
// process's exit code, so its defers run before the exit. ctx and stop are
// separated from the signal wiring that builds them so a test can drive this
// with an ordinary cancellable context instead of a real OS signal.
func serve(ctx context.Context, stop context.CancelFunc) int {
	defer stop()
	h, closeMCP, err := newHarness(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[runtime] %v\n", err)
		return 1
	}
	defer closeMCP()
	addr := runtimehost.AddrFromEnv()
	logf("[runtime] run api on %s", addr)
	if err := runtimehost.New(h).ListenAndServe(ctx, addr); err != nil {
		fmt.Fprintf(os.Stderr, "[runtime] %v\n", err)
		return 1
	}
	return 0
}
