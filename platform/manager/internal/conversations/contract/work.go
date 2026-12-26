package contract

import (
	"encoding/json"
	"fmt"
	"time"
)

// The work result's turns and tool calls: what the RUNTIME saw the run do. The
// manager never sees a model call or a tool call, so the runtime reports them
// and the manager records one activity hop each — telemetry only, never
// written to the Conversation.
//
// A runtime that reports neither stays conformant, and its runs draw exactly
// the hops they drew before. A fact the runtime cannot determine is OMITTED,
// never reported as zero: zero tokens is a real, different value.

// Bounds on the report. A report over any of them is REFUSED with a 400
// rather than trimmed, so a runtime that overflows hears it instead of drawing
// a silently shortened picture. Conformant runtimes trim to these bounds
// before posting, which keeps the refusal from ever costing a run its answer.
const (
	// MaxReportedTurns bounds turns[]. An agent loop runs tens of turns, not
	// hundreds; past this the per-turn picture has stopped being readable.
	MaxReportedTurns = 200
	// MaxReportedToolCalls bounds toolCalls[], on the same grounds.
	MaxReportedToolCalls = 200
	// MaxReportedField bounds every string in a turn or a tool call. These
	// are identifiers — a model name, a tool name, a server key, a stop
	// reason — never free text, so the bound is the event data map's own.
	MaxReportedField = 200 // equals activity.MaxDataValue; a handler test pins the two together
)

// Turn is one model call the run made.
type Turn struct {
	// Model is the model the call went to, as the runtime names it.
	Model string `json:"model,omitempty"`
	// TokensIn is every input token the call consumed, cache reads included,
	// as far as the vendor reports them.
	TokensIn *int64 `json:"tokensIn,omitempty"`
	// TokensOut is the output tokens the call produced.
	TokensOut *int64 `json:"tokensOut,omitempty"`
	// CacheReadTokens is the part of `tokensIn` served from the provider's
	// prompt cache. Omitted by a vendor that reports none.
	CacheReadTokens *int64 `json:"cacheReadTokens,omitempty"`
	// CacheCreationTokens is the part of `tokensIn` written INTO the provider's
	// prompt cache by this call — where a cache a later turn reads was made.
	// Omitted by a vendor that reports none.
	CacheCreationTokens *int64 `json:"cacheCreationTokens,omitempty"`
	// StopReason is why the model stopped: end of turn, tool use, max tokens.
	StopReason string `json:"stopReason,omitempty"`
}

// ToolCall is one tool call the run made. Its input and output are NEVER
// reported — a shell command or a file's contents is content, and content has
// no place in telemetry.
type ToolCall struct {
	// Tool is the tool's name in the agent-ops vocabulary: `Bash`, `Read`,
	// or `mcp__<server>__<tool>`.
	Tool string `json:"tool"`
	// Server is the MCP server the call reached. EMPTY for a built-in tool,
	// which then records a hop with no destination.
	Server string `json:"server,omitempty"`
	// DurationMs is the wall time from the call to its result.
	DurationMs *int64 `json:"durationMs,omitempty"`
	// ResultBytes is the size of the result the tool returned.
	ResultBytes *int64 `json:"resultBytes,omitempty"`
}

// WorkDone is what a runtime reports when a unit finishes (POST /work/done).
type WorkDone struct {
	// Convo is the Conversation this report is for.
	Convo string `json:"convo"`
	// RunID is the unit's own id, round-tripped.
	RunID string `json:"runId"`
	// Status is "succeeded" or "failed". The manager treats any other
	// value as a failed run.
	Status string `json:"status"`
	// ExitCode is the process exit code, when the runtime has one to
	// report.
	ExitCode *int32 `json:"exitCode,omitempty"`
	// RuntimeContextID is the handle for the context this run leaves behind —
	// the one to continue next time. Runtimes may report it on a FAILED run too:
	// a crash after the context was established should not strand it.
	RuntimeContextID string `json:"runtimeContextId,omitempty"`
	// SessionID is the retired spelling, accepted for one release so an older
	// runtime image keeps working. DEPRECATED.
	SessionID string `json:"sessionId,omitempty"`
	// Continuity says what happened to the context this run was asked to
	// continue: "continued", "new", or "unavailable" (a new one was needed
	// because the named context could not be reached).
	//
	// The manager cannot infer this. It sends a handle and receives a
	// handle, and when they differ it has no way to tell an agent that
	// branched deliberately from one that was forced to start over. The
	// runtime knows, because it is the component that tried.
	//
	// ABSENT MEANS NO CLAIM: a runtime that does not implement it keeps today's
	// behaviour, because an addition to the contract must not make an existing
	// runtime look broken.
	Continuity string `json:"continuity,omitempty"`
	// ContinuityReason is free text from the runtime explaining why a context
	// could not be continued. Recorded VERBATIM — the manager does not know
	// where any given runtime keeps its context, so any explanation it invented
	// would be confident and sometimes wrong.
	ContinuityReason string `json:"continuityReason,omitempty"`
	// Result is the run's answer. Truncated to 2000 bytes by the manager,
	// never refused for length.
	Result string `json:"result,omitempty"`
	// Brief is what the runtime extracted as this conversation's one- or
	// two-sentence description (design D-I) — a contract field, never a
	// parsed section of `result`. LATEST-WINS, the same rule as
	// `runtimeContextId`: absent leaves the stored one untouched.
	Brief string `json:"brief,omitempty"`
	// Turns is one entry per model call this run made, bounded in count and
	// field size (workreport.go). It becomes one activity hop and nothing
	// else — telemetry, never written to the Conversation.
	Turns []Turn `json:"turns,omitempty"`
	// ToolCalls is one entry per tool call this run made, bounded in count
	// and field size (workreport.go). It becomes one activity hop and
	// nothing else — telemetry, never written to the Conversation.
	ToolCalls []ToolCall `json:"toolCalls,omitempty"`
}

// Validate refuses a report over the bounds, naming the bound it broke.
func (d *WorkDone) Validate() error {
	if n := len(d.Turns); n > MaxReportedTurns {
		return fmt.Errorf("turns: %d reported, at most %d allowed", n, MaxReportedTurns)
	}
	if n := len(d.ToolCalls); n > MaxReportedToolCalls {
		return fmt.Errorf("toolCalls: %d reported, at most %d allowed", n, MaxReportedToolCalls)
	}
	for i, t := range d.Turns {
		if err := fieldsWithin(fmt.Sprintf("turns[%d]", i), map[string]string{
			"model": t.Model, "stopReason": t.StopReason}); err != nil {
			return err
		}
		if err := nonNegative(fmt.Sprintf("turns[%d]", i), map[string]*int64{
			"tokensIn": t.TokensIn, "tokensOut": t.TokensOut,
			"cacheReadTokens": t.CacheReadTokens, "cacheCreationTokens": t.CacheCreationTokens}); err != nil {
			return err
		}
	}
	for i, c := range d.ToolCalls {
		if err := fieldsWithin(fmt.Sprintf("toolCalls[%d]", i), map[string]string{
			"tool": c.Tool, "server": c.Server}); err != nil {
			return err
		}
		if err := nonNegative(fmt.Sprintf("toolCalls[%d]", i), map[string]*int64{
			"durationMs": c.DurationMs, "resultBytes": c.ResultBytes}); err != nil {
			return err
		}
	}
	return nil
}

func fieldsWithin(at string, fields map[string]string) error {
	for name, v := range fields {
		if len(v) > MaxReportedField {
			return fmt.Errorf("%s.%s: %d bytes, at most %d allowed", at, name, len(v), MaxReportedField)
		}
	}
	return nil
}

func nonNegative(at string, fields map[string]*int64) error {
	for name, v := range fields {
		if v != nil && *v < 0 {
			return fmt.Errorf("%s.%s: must not be negative", at, name)
		}
	}
	return nil
}

// Continuity report values. Runtime-agnostic by construction: they describe what
// happened to a CONTEXT, naming no session, no flag and no storage medium.
const (
	// ContinuityContinued: the run continued the context it was given.
	ContinuityContinued = "continued"
	// ContinuityNew: the run started a new context, having been given none.
	ContinuityNew = "new"
	// ContinuityUnavailable: the run was given a handle and could not reach the
	// context it named. This is the one that means context was LOST.
	ContinuityUnavailable = "unavailable"
)

// ContextReport is what the context-sync sidecar posts: one operation.
type ContextReport struct {
	Kind         string `json:"kind"`
	Conversation string `json:"conversation"`
	Reason       string `json:"reason,omitempty"`
	Bytes        int64  `json:"bytes,omitempty"`
	Files        int    `json:"files,omitempty"`
	Quiesced     bool   `json:"quiesced,omitempty"`
	Found        bool   `json:"found,omitempty"`
	DurationMs   int64  `json:"durationMs,omitempty"`
	Error        string `json:"error,omitempty"`
}

// ClaimWork asks for the next unit of work for one runtime pod (GET /work):
// the next waiting input of Conversation, claimed for Pod, waiting up to
// WaitSeconds for one to arrive. Answering nothing is not a failure.
type ClaimWork struct {
	// Conversation is the conversation's ID, the identity the pod holds.
	Conversation string `json:"conversation"`
	// Pod is the claiming pod's name, the consumer the claim is held under.
	Pod         string `json:"pod,omitempty"`
	WaitSeconds int    `json:"waitSeconds,omitempty"`
}

// MaxClaimWaitSeconds bounds how long one claim waits for work.
const MaxClaimWaitSeconds = 30

// WorkClaimed answers a ClaimWork.
type WorkClaimed struct {
	// Unit is the work unit as the runtime reads it, JSON-serialized; empty when
	// nothing was waiting.
	Unit json.RawMessage `json:"unit,omitempty"`
}

// WorkRecorded answers a WorkDone and a ContextReport.
type WorkRecorded struct{}

// OrphanSweep is one pass of the orphan sweep: it deletes the runtime pods and
// MCP ConfigMaps whose conversation record is gone, answering how many it
// deleted. The record is not a Kubernetes object under every backend, so the
// garbage collector cannot do it.
type OrphanSweep struct{}

// InputMigration is one pass of the input migration sweep: it moves the inputs
// a release before the input queue left on conversation records onto the queue,
// answering how many it moved.
type InputMigration struct{}

// ReconcileConversation asks for one reconcile pass of the named conversation.
type ReconcileConversation struct{ Name, Namespace string }

// ReconcileResult is what a reconcile pass asks of its trigger: run again, now
// or after a delay.
type ReconcileResult struct {
	Requeue      bool          `json:"requeue,omitempty"`
	RequeueAfter time.Duration `json:"requeueAfter,omitempty"`
}
