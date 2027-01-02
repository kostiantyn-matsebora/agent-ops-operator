// The agent loop: chat -> tool calls -> execute -> append -> repeat, bounded by
// the unit's maxTurns, streaming a readable transcript to stdout.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/workclient"
)

const baseSystemPrompt = `You are an operations agent running inside a Kubernetes cluster on behalf of agent-ops. ` +
	`Investigate with the tools you are given, then answer the person or the alert plainly in markdown. ` +
	`Call a tool only when its result changes your answer; when you have the answer, reply without calling tools.`

// Agent runs units.
type Agent struct {
	Chat              chatter
	Registry          *Registry
	Store             *ContextStore
	Workspace         string
	NumCtx            int
	ModelCanCallTools bool
	Model             string
	Out               io.Writer
	Logf              func(string, ...any)
	// Trace is this pod's trace sender (design runtime-trace) -- RT-2's one
	// other transport beside stdout. A nil Trace is a permanently-off
	// sender (workclient.TraceSender's own nil-receiver methods), so a test
	// building an Agent with no Trace at all keeps working unchanged.
	Trace *workclient.TraceSender
}

const defaultMaxTurns = 60

// resolvePrompt renders the unit's prompt.
func (a *Agent) resolvePrompt(u workclient.WorkUnit) (string, error) {
	prompt := u.PromptText
	if prompt == "" && u.PromptFile != "" {
		p, err := safeJoin(a.Workspace, u.PromptFile)
		if err != nil {
			return "", fmt.Errorf("prompt file: %w", err)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return "", fmt.Errorf("prompt read: %w", err)
		}
		prompt = string(data)
		for k, v := range u.PromptVars {
			prompt = strings.ReplaceAll(prompt, "{{"+k+"}}", v)
		}
	}
	if strings.TrimSpace(prompt) == "" {
		return "", errors.New("empty prompt")
	}
	return prompt, nil
}

// failed reports a run that never reached the model loop at all -- no
// process ran, so ExitCode is omitted rather than carrying a made-up code.
func failed(result string) workclient.RunResult {
	return workclient.RunResult{Status: "failed", Result: result}
}

// Run executes one unit end to end. It never panics on a bad unit and never
// returns an empty result on failure. Every ending carries the calls the run
// made before it, a failed one included.
func (a *Agent) Run(ctx context.Context, u workclient.WorkUnit) workclient.RunResult {
	a.Trace.BeginRun(u.RunID)
	defer a.Trace.EndRun()
	calls := &callLog{}
	res := a.run(ctx, u, calls)
	res.Turns, res.ToolCalls = calls.report()
	return res
}

// runState is one run's mutable state between turns: the transcript being
// extended, the turn's own messages, and what the model is offered.
type runState struct {
	t          *Transcript
	continuity string
	system     Message
	turn       []Message
	tools      []ToolDef
	granted    []Tool
	budget     int
	maxTurns   int
	nudged     bool
	calls      *callLog
	// toolSeq is a fallback trace correlation id, used only when a tool
	// call carries no ID of its own -- see traceToolCallID.
	toolSeq int
}

// outcome builds a RunResult carrying the run's own context handle and
// continuity.
func (rs *runState) outcome(status string, code int32, result string) workclient.RunResult {
	return workclient.RunResult{Status: status, ExitCode: workclient.ExitCode(code), RuntimeContextID: rs.t.ID, Continuity: rs.continuity, Result: result}
}

// save appends the turn's own messages to the transcript, so a run that fails
// mid-way still records what it did.
func (a *Agent) save(rs *runState) {
	rs.t.Messages = append(rs.t.Messages, rs.turn...)
	if err := a.Store.Save(rs.t); err != nil {
		a.Logf("[runtime] context save: %v", err)
	}
}

func (a *Agent) run(ctx context.Context, u workclient.WorkUnit, calls *callLog) workclient.RunResult {
	prompt, err := a.resolvePrompt(u)
	if err != nil {
		return failed(err.Error())
	}
	if a.Model == "" {
		return failed("no model: OLLAMA_MODEL is unset and the Ollama server does not have exactly one model pulled — " +
			"set ollama.model to the one this route should use")
	}

	granted, allowed := a.gateTools(u)
	if len(allowed) > 0 && !a.ModelCanCallTools {
		return failed(fmt.Sprintf("this route grants tools (%s) but model %q cannot call tools — "+
			"choose a model whose capabilities include tools, or route this Pipeline elsewhere",
			strings.Join(allowed, ","), a.Model))
	}

	t, continuity, refused := a.openContext(u)
	if refused != nil {
		return *refused
	}
	a.Logf("[runtime] run %s continuity=%s context=%s thread=%s", u.RunID, continuity, t.ID, threadOf(u))

	system := Message{Role: "system", Content: baseSystemPrompt}
	if u.SystemPrompt != "" {
		system.Content += "\n\n" + u.SystemPrompt
	}
	maxTurns := int(u.MaxTurns)
	if maxTurns <= 0 {
		maxTurns = defaultMaxTurns
	}
	rs := &runState{
		t: t, continuity: continuity, system: system,
		turn:  []Message{{Role: "user", Content: prompt}},
		tools: toolDefs(granted), granted: granted,
		// Reserve a quarter of the window for the answer.
		budget:   a.NumCtx * 3 / 4,
		maxTurns: maxTurns,
		calls:    calls,
	}
	return a.converse(ctx, rs)
}

// gateTools composes the unit's allowlist and applies the gate, ONCE. It
// returns the granted tools and the composed allowlist.
//
// The allowlist: the wiring's half from the unit, the agent definition's
// half from the checkout, composed per mode — then the gate.
// AgentFile (an absolute path, exclusive with Agent) is used as-is when
// present — the manager already resolved it.
func (a *Agent) gateTools(u workclient.WorkUnit) (granted []Tool, allowed []string) {
	var declared []string
	if u.AgentFile != "" {
		declared = agentFileDeclaredTools(u.AgentFile, a.Logf)
	} else {
		declared = agentDeclaredTools(a.Workspace, u.Agent, a.Logf)
	}
	allowed = composeAllowedTools(declared, u.AllowedTools, u.ToolsMode)
	granted, unavailable, ignored, uninterpretable := a.Registry.Gate(allowed)
	a.Logf("[runtime] tools agent=%s declared=%d wiring=%d mode=%s -> %s",
		orDash(orDefault(u.Agent, u.AgentFile)), len(declared), len(splitList(u.AllowedTools)), orDefault(u.ToolsMode, ModeMerge), toolNames(granted))
	for _, p := range unavailable {
		a.Logf("[runtime] allowlist entry %q: no built-in and no connected MCP server provides it — unavailable on this runtime", p)
	}
	for _, p := range ignored {
		a.Logf("[runtime] allowlist entry %q: a narrowing specifier this runtime cannot honour — grants nothing", p)
	}
	for _, p := range uninterpretable {
		a.Logf("[runtime] allowlist entry %q: a wildcard position this runtime's matcher cannot interpret — logged as uninterpretable, grants nothing", p)
	}
	return granted, allowed
}

// openContext continues the unit's context handle or starts a new transcript.
// A non-nil result is a run refused because a promised context is not there.
func (a *Agent) openContext(u workclient.WorkUnit) (t *Transcript, continuity string, refused *workclient.RunResult) {
	id := u.ContextID()
	if id == "" {
		return a.Store.New(u.Convo), workclient.ContinuityNew, nil
	}
	t, err := a.Store.Load(id)
	switch {
	case err == nil:
		return t, workclient.ContinuityContinued, nil
	case errors.Is(err, ErrContextMissing):
		reason := fmt.Sprintf("the stored context for this conversation could not be reached — no transcript %s under %s "+
			"(is /data/context backed by a durable volume? without one it dies with the pod)", id, a.Store.Dir)
		a.Logf("[runtime] %s — failing rather than answering without it", reason)
		return nil, "", &workclient.RunResult{Status: "failed", ExitCode: workclient.ExitCode(1), Continuity: workclient.ContinuityUnavailable, ContinuityReason: reason,
			Result: "⚠️ **This conversation cannot be continued.**\n\n" +
				"Its stored context is no longer available, so answering now would mean answering with no memory of " +
				"what came before — including anything already done. Start a new conversation to continue.\n\n" +
				"Reason: " + reason}
	default:
		// The STORE did not answer -- an OUTAGE, never a loss: this is not
		// the same as the handle being confirmed gone above, so it must
		// never report `continued`, which would tell the manager a context
		// recovery happened when none did. Fail without touching the
		// handle so the next attempt can still try it.
		reason := "context store unavailable: " + err.Error()
		return nil, "", &workclient.RunResult{Status: "failed", ExitCode: workclient.ExitCode(1), RuntimeContextID: id, Continuity: workclient.ContinuityUnavailable, ContinuityReason: reason,
			Result: reason}
	}
}

// converse runs the model loop until a final answer, a failure or the turn
// limit.
func (a *Agent) converse(ctx context.Context, rs *runState) workclient.RunResult {
	for i := 1; i <= rs.maxTurns; i++ {
		if res := a.step(ctx, rs); res != nil {
			return *res
		}
	}
	a.save(rs)
	return rs.outcome("failed", 1, fmt.Sprintf("turn limit reached: %d turns without a final answer", rs.maxTurns))
}

// step is one model turn. A non-nil result ends the run.
func (a *Agent) step(ctx context.Context, rs *runState) *workclient.RunResult {
	history := append(append([]Message{}, rs.t.Messages...), rs.turn[:len(rs.turn)-1]...)
	messages, dropped := Trim(rs.system, history, rs.turn[len(rs.turn)-1], rs.budget)
	if dropped > 0 {
		a.Logf("[runtime] context window: dropped %d oldest message(s) to fit num_ctx=%d", dropped, a.NumCtx)
	}
	fmt.Fprintf(a.Out, "[model] ")
	resp, err := a.Chat.Chat(ctx, messages, rs.tools, traceWriter{Writer: a.Out, trace: a.Trace})
	fmt.Fprintln(a.Out)
	if err != nil {
		a.save(rs)
		res := rs.outcome("failed", 1, "inference failed: "+err.Error())
		return &res
	}
	rs.calls.turn(resp.Usage)
	rs.turn = append(rs.turn, resp)
	if len(resp.ToolCalls) == 0 {
		return a.finalAnswer(rs, resp)
	}
	a.runToolCalls(ctx, rs, resp.ToolCalls)
	return nil
}

// finalAnswer settles a turn with no tool calls. A nil result means the model
// was nudged and the loop continues.
func (a *Agent) finalAnswer(rs *runState, resp Message) *workclient.RunResult {
	result := strings.TrimSpace(resp.Content)
	if result == "" && resp.Usage != nil && resp.Usage.StopReason == "length" {
		a.save(rs)
		res := rs.outcome("failed", 1, lengthStopMessage(resp.Usage))
		return &res
	}
	if result == "" && !rs.nudged {
		// A small model sometimes ends a turn with nothing — usually a
		// tool call it could not form, which the server drops unseen.
		// One nudge costs a turn and recovers most of them; a second
		// empty answer is reported as what it is.
		rs.nudged = true
		a.Logf("[runtime] the model returned an empty answer — asking once for a text answer")
		rs.turn = append(rs.turn, Message{Role: "user", Content: "Your last message was empty. Answer the request now, in text, using only what you already know or the tools you were given."})
		return nil
	}
	a.save(rs)
	if result == "" {
		res := rs.outcome("failed", 1, "the model returned an empty answer twice")
		return &res
	}
	// Extracted before returning: the brief is a contract field, never
	// a displayed section, so it must not reach Result.
	result, brief := extractBrief(result)
	res := rs.outcome("succeeded", 0, result)
	res.Brief = brief
	return &res
}

// runToolCalls executes each call the model made and appends its result to the
// turn. Each one also gets a tool.start/tool.end trace pair (design
// runtime-trace) -- ollama's wire format hands back a tool call's name and
// arguments only once it is already complete (docs/api.md's own streaming
// example), never a partial one, so RT-7 means no tool.update is ever
// emitted here, only the two kinds the vendor actually produces.
func (a *Agent) runToolCalls(ctx context.Context, rs *runState, toolCalls []ToolCall) {
	for _, call := range toolCalls {
		name := call.Function.Name
		args := string(call.Function.Arguments)
		callID := traceToolCallID(call, rs)
		a.Trace.Emit(workclient.TraceEvent{Kind: workclient.TraceKindToolStart, ToolCallID: callID, Tool: name, Arguments: args})

		logged := args
		if len(logged) > 160 {
			logged = logged[:160] + "…"
		}
		fmt.Fprintf(a.Out, "[tool] %s %s\n", name, logged)
		started := time.Now()
		text, isErr := a.execute(ctx, rs.granted, call)
		rs.calls.tool(name, time.Since(started), len(text))
		outcome := "ok"
		if isErr {
			outcome = "error"
		}
		fmt.Fprintf(a.Out, "[tool] %s -> %s, %d bytes\n", name, outcome, len(text))
		success := !isErr
		a.Trace.Emit(workclient.TraceEvent{Kind: workclient.TraceKindToolEnd, ToolCallID: callID, Output: text, Success: &success})
		rs.turn = append(rs.turn, Message{Role: "tool", ToolName: name, Content: text})
	}
}

// traceToolCallID names the tool call a trace's tool.start/tool.end pair
// belongs to. ollama's own ToolCall.ID mirrors the vendor field when a model
// sends one (most still don't), and a run-scoped counter stands in
// otherwise -- toolCallId is REQUIRED on every tool.* event, unlike the
// event kinds themselves, so there is always one to report even when the
// vendor supplies none.
func traceToolCallID(call ToolCall, rs *runState) string {
	if call.ID != "" {
		return call.ID
	}
	rs.toolSeq++
	return fmt.Sprintf("call-%d", rs.toolSeq)
}

// traceWriter tees the streamed answer to a.Out, RT-2's own stdout channel,
// unchanged, and -- only when a trace is live -- to a parallel
// TraceKindText event per chunk: the exact bytes already being written,
// never a second read of them. A nil trace (workclient.TraceSender's own
// nil-receiver Emit) makes this a plain passthrough.
type traceWriter struct {
	io.Writer
	trace *workclient.TraceSender
}

func (w traceWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if n > 0 {
		w.trace.Emit(workclient.TraceEvent{Kind: workclient.TraceKindText, Text: string(p[:n])})
	}
	return n, err //nolint:wrapcheck // io.Writer's contract is the bare error
}

// execute runs one call against the GRANTED set. A name outside it — the gate
// was applied to what was advertised, so this is the model inventing one —
// gets a readable error, never an execution.
func (a *Agent) execute(ctx context.Context, granted []Tool, call ToolCall) (string, bool) {
	for _, t := range granted {
		if t.Name != call.Function.Name {
			continue
		}
		text, isErr, err := t.Call(ctx, call.Function.Arguments)
		if err != nil {
			return "error: " + err.Error(), true
		}
		return text, isErr
	}
	return fmt.Sprintf("error: tool %q is not available; the tools you may call are: %s", call.Function.Name, toolNames(granted)), true
}

func toolNames(tools []Tool) string {
	if len(tools) == 0 {
		return "(none)"
	}
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}
	return strings.Join(names, ",")
}

func orDash(s string) string { return orDefault(s, "-") }
func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
func threadOf(u workclient.WorkUnit) string {
	if u.ThreadID == nil {
		return "general"
	}
	return *u.ThreadID
}

// lengthStopMessage names a turn that ended on the token limit with no text,
// with the counts, in place of a bare "empty answer".
func lengthStopMessage(u *Usage) string {
	in, out := int64(0), int64(0)
	if u.TokensIn != nil {
		in = *u.TokensIn
	}
	if u.TokensOut != nil {
		out = *u.TokensOut
	}
	return fmt.Sprintf("The model stopped at its token limit before answering (stop reason length; %d input tokens, %d output tokens) — raise the context window or the maximum output tokens, or shorten what the agent reads.", in, out)
}
