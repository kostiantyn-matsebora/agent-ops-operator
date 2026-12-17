// Work contract types: the unit the manager dispatches and the report this
// runtime returns. The queue protocol around them is the input-consumer's,
// and the run API is the runtime-host library's.
//
// The types MIRROR platform/manager/internal/dispatch.WorkUnit and
// internal/httpapi.workDone field for field. Nothing here imports the manager —
// this module is self-contained by the repository's rule, and the wire format
// is the contract, not the Go type.
package main

import "github.com/kostiantyn-matsebora/agent-ops-operator/runtimes/ollama/internal/runtimehost"

// WorkUnit is one dispatched run.
type WorkUnit struct {
	RunID    string  `json:"runId"`
	Convo    string  `json:"convo"`
	ThreadID *string `json:"threadId,omitempty"`
	// RuntimeContextID is THIS runtime's own handle, echoed back from the last
	// run. Empty means start fresh.
	RuntimeContextID string `json:"runtimeContextId,omitempty"`
	// ResumeSessionID is the retired spelling, read for one release.
	ResumeSessionID string            `json:"resumeSessionId,omitempty"`
	PromptFile      string            `json:"promptFile,omitempty"`
	PromptText      string            `json:"promptText,omitempty"`
	PromptVars      map[string]string `json:"promptVars,omitempty"`
	Agent           string            `json:"agent,omitempty"`
	// AgentFile is an absolute path, exclusive with Agent — the manager's
	// already-resolved definition for this unit (multi-repo-workspace). When
	// set, it is read in place of resolving Agent under Workspace.
	AgentFile    string `json:"agentFile,omitempty"`
	SystemPrompt string `json:"systemPrompt,omitempty"`
	AllowedTools string `json:"allowedTools,omitempty"`
	ToolsMode    string `json:"toolsMode,omitempty"`
	MaxTurns     int32  `json:"maxTurns,omitempty"`
	// RepoContext mirrors internal/dispatch.WorkUnit's own field (member-shared-workspace,
	// runtime-contract RT-5/RT-5.1): sent only for "omit", absent for "load"/unset, the
	// same convention ToolsMode's absent-means-merge already uses. This runtime has no
	// path that loads repository context (CLAUDE.md, rules, skills, commands, hooks,
	// settings) in the first place -- see repocontext_test.go -- so the field is read
	// nowhere else; it exists on this struct only so a test can construct a unit
	// carrying it.
	RepoContext string `json:"repoContext,omitempty"`
}

// ContextID reads the handle under its current name, falling back to the
// retired one for one release.
func (u WorkUnit) ContextID() string {
	if u.RuntimeContextID != "" {
		return u.RuntimeContextID
	}
	return u.ResumeSessionID
}

// exitCode is the pointer RunResult.ExitCode wants -- a literal can't have
// its address taken inline.
func exitCode(n int32) *int32 { return &n }

// Continuity values the manager understands.
const (
	ContinuityContinued   = "continued"
	ContinuityNew         = "new"
	ContinuityUnavailable = "unavailable"
)

// RunResult is what executing a unit produced. It is the host's Report, the
// body the manager's POST /work/done takes, and the host trims it to the
// published bounds.
type RunResult = runtimehost.Report

// TurnReport and ToolCallReport are one model call and one tool call.
type (
	TurnReport     = runtimehost.TurnReport
	ToolCallReport = runtimehost.ToolCallReport
)
