// Work contract plumbing: the unit the manager dispatches, the report this
// runtime returns, the long-poll and the retried report.
//
// The types MIRROR platform/manager/internal/dispatch.WorkUnit and
// internal/httpapi.workDone field for field. Nothing here imports the manager —
// this module is self-contained by the repository's rule, and the wire format
// is the contract, not the Go type.
package workclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/baseclient"
)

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

// ExitCode is the pointer RunResult.ExitCode wants -- a literal can't have
// its address taken inline.
func ExitCode(n int32) *int32 { return &n }

// Continuity values the manager understands.
const (
	ContinuityContinued   = "continued"
	ContinuityNew         = "new"
	ContinuityUnavailable = "unavailable"
)

// RunResult is what executing a unit produced, before it is addressed.
type RunResult struct {
	Status string `json:"status"`
	// ExitCode is the run's synthetic process result -- set once the model
	// loop has made at least one turn, omitted entirely when nothing ran
	// (a bad prompt, a missing model, an unreadable context: the manager
	// must not read a code here as "ran and failed").
	ExitCode         *int32 `json:"ExitCode,omitempty"`
	RuntimeContextID string `json:"runtimeContextId,omitempty"`
	Continuity       string `json:"continuity,omitempty"`
	ContinuityReason string `json:"continuityReason,omitempty"`
	Result           string `json:"result,omitempty"`
	// Brief is what this runtime extracted as the conversation's one- or
	// two-sentence description (design D-I) — a contract field, never a
	// parsed section of Result.
	Brief string `json:"brief,omitempty"`
	// Turns and ToolCalls are what the run did, for the manager's activity
	// graph (report.go). Absent when the run made no call.
	Turns     []TurnReport     `json:"turns,omitempty"`
	ToolCalls []ToolCallReport `json:"toolCalls,omitempty"`
}

// doneReport is the POST /work/done body.
type doneReport struct {
	Convo string `json:"convo"`
	RunID string `json:"runId"`
	RunResult
	// SessionID carries the handle under the retired spelling for one release,
	// so this image also works against an older manager.
	SessionID string `json:"sessionId,omitempty"`
}

// Control talks to $CONTROL_URL.
type Control struct {
	BaseURL string
	Convo   string
	Pod     string
	HTTP    *http.Client
}

// Poll long-polls /work once. A nil unit with a nil error means no work.
func (c *Control) Poll(ctx context.Context) (*WorkUnit, error) {
	q := url.Values{"convo": {c.Convo}, "pod": {c.Pod}, "wait": {"25"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/work?"+q.Encode(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("GET /work: build request: %w", err)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET /work: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		// A 204 is "no work due", not a failure: the public contract is (nil, nil), which
		// the one caller (runtimes/ollama) reads as "poll again".
		return nil, nil //nolint:nilnil // documented no-work signal; a sentinel would change Poll's public contract
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("GET /work: %s", resp.Status)
	}
	var unit WorkUnit
	if err := json.NewDecoder(resp.Body).Decode(&unit); err != nil {
		return nil, fmt.Errorf("GET /work: decode: %w", err)
	}
	return &unit, nil
}

// Report POSTs /work/done with the reference runtime's cadence: up to 60
// attempts, ten seconds apart. The report is the one durable fact about the
// run, so it is worth ten minutes of trying.
//
// A DEFINITIVE rejection -- any 4xx other than 408/429 -- means the manager
// refused the report's content: resending the same bytes cannot change the
// verdict, so it is logged with its status and body and NOT retried, the
// caller's own poll loop resuming immediately. A transport error, a timeout
// or any other status keeps the bounded retry.
func (c *Control) Report(ctx context.Context, runID string, r RunResult, sleep func(time.Duration)) error {
	// doneReport holds only strings, numbers and slices of them, so Marshal cannot fail.
	body, _ := json.Marshal(doneReport{Convo: c.Convo, RunID: runID, RunResult: r, SessionID: r.RuntimeContextID})
	var last error
	for i := 0; i < 60; i++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/work/done", bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("POST /work/done: build request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.HTTP.Do(req)
		if err != nil {
			last = fmt.Errorf("POST /work/done: %w", err)
			sleep(10 * time.Second)
			continue
		}
		respBody := baseclient.ReadErrorBody(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode/100 == 2 {
			return nil
		}
		if isDefinitiveRejection(resp.StatusCode) {
			return fmt.Errorf("POST /work/done: definitive rejection, not retried: %s: %s",
				resp.Status, respBody)
		}
		last = fmt.Errorf("POST /work/done: %s", resp.Status)
		sleep(10 * time.Second)
	}
	return last
}

// isDefinitiveRejection is a 4xx the manager will never accept unchanged --
// 408 (timeout) and 429 (rate limit) are transient by nature and keep their
// retry instead.
func isDefinitiveRejection(status int) bool {
	return status/100 == 4 && status != http.StatusRequestTimeout && status != http.StatusTooManyRequests
}

// The manager's report bounds. Over any of them it refuses the whole report,
// so a runtime trims to them first.
const (
	MaxReportedTurns     = 200
	MaxReportedToolCalls = 200
	MaxReportedField     = 200
)

// TurnReport is one model call. A count the server did not send is omitted.
type TurnReport struct {
	Model      string `json:"model,omitempty"`
	TokensIn   *int64 `json:"tokensIn,omitempty"`
	TokensOut  *int64 `json:"tokensOut,omitempty"`
	StopReason string `json:"stopReason,omitempty"`
}

// ToolCallReport is one tool call. Server is empty for a built-in tool.
type ToolCallReport struct {
	Tool        string `json:"tool"`
	Server      string `json:"server,omitempty"`
	DurationMs  *int64 `json:"durationMs,omitempty"`
	ResultBytes *int64 `json:"resultBytes,omitempty"`
}
