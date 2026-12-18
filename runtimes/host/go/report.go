package runtimehost

import (
	"unicode/utf8"
)

// The published bounds of docs/contracts/runtime.md. The manager refuses a
// report over the first three and truncates the last two, so the host trims
// to all of them, once, whatever a harness returned.
const (
	MaxTurns     = 200
	MaxToolCalls = 200
	MaxField     = 200
	MaxResult    = 2000
	MaxBrief     = 512
)

// Report is the completion report of one unit, the body the manager's
// POST /work/done takes. A harness returns it and the host trims it.
type Report struct {
	Status string `json:"status"`
	// ExitCode is the run's synthetic process result. Omitted entirely when
	// nothing ran, so the manager never reads a code as "ran and failed".
	ExitCode         *int32 `json:"exitCode,omitempty"`
	RuntimeContextID string `json:"runtimeContextId,omitempty"`
	Continuity       string `json:"continuity,omitempty"`
	ContinuityReason string `json:"continuityReason,omitempty"`
	Result           string `json:"result,omitempty"`
	Brief            string `json:"brief,omitempty"`
	// Turns is a fact about the run, never content.
	Turns []TurnReport `json:"turns,omitempty"`
	// ToolCalls is a fact about the run, never content.
	ToolCalls []ToolCallReport `json:"toolCalls,omitempty"`
}

// TurnReport is one model call. A count the server did not send is omitted.
type TurnReport struct {
	Model               string `json:"model,omitempty"`
	TokensIn            *int64 `json:"tokensIn,omitempty"`
	TokensOut           *int64 `json:"tokensOut,omitempty"`
	CacheReadTokens     *int64 `json:"cacheReadTokens,omitempty"`
	CacheCreationTokens *int64 `json:"cacheCreationTokens,omitempty"`
	StopReason          string `json:"stopReason,omitempty"`
}

// ToolCallReport is one tool call. Server is empty for a built-in tool.
type ToolCallReport struct {
	Tool        string `json:"tool"`
	Server      string `json:"server,omitempty"`
	DurationMs  *int64 `json:"durationMs,omitempty"`
	ResultBytes *int64 `json:"resultBytes,omitempty"`
}

// Trim returns r within the published bounds. It never mutates r's slices.
func (r Report) Trim() Report {
	r.Status = ClipBytes(r.Status, MaxField)
	r.RuntimeContextID = ClipBytes(r.RuntimeContextID, MaxField)
	r.Continuity = ClipBytes(r.Continuity, MaxField)
	r.ContinuityReason = ClipBytes(r.ContinuityReason, MaxField)
	r.Result = ClipBytes(r.Result, MaxResult)
	r.Brief = ClipBytes(r.Brief, MaxBrief)
	r.Turns = trimTurns(r.Turns)
	r.ToolCalls = trimToolCalls(r.ToolCalls)
	return r
}

func trimTurns(in []TurnReport) []TurnReport {
	if len(in) == 0 {
		return nil
	}
	in = in[:min(len(in), MaxTurns)]
	out := make([]TurnReport, len(in))
	for i, t := range in {
		out[i] = TurnReport{
			Model:               ClipBytes(t.Model, MaxField),
			TokensIn:            nonNegative(t.TokensIn),
			TokensOut:           nonNegative(t.TokensOut),
			CacheReadTokens:     nonNegative(t.CacheReadTokens),
			CacheCreationTokens: nonNegative(t.CacheCreationTokens),
			StopReason:          ClipBytes(t.StopReason, MaxField),
		}
	}
	return out
}

func trimToolCalls(in []ToolCallReport) []ToolCallReport {
	if len(in) == 0 {
		return nil
	}
	in = in[:min(len(in), MaxToolCalls)]
	out := make([]ToolCallReport, len(in))
	for i, c := range in {
		out[i] = ToolCallReport{
			Tool:        ClipBytes(c.Tool, MaxField),
			Server:      ClipBytes(c.Server, MaxField),
			DurationMs:  nonNegative(c.DurationMs),
			ResultBytes: nonNegative(c.ResultBytes),
		}
	}
	return out
}

// nonNegative drops a negative count: the manager refuses one, and an absent
// count is the honest reading of a number that cannot be right.
func nonNegative(n *int64) *int64 {
	if n == nil || *n < 0 {
		return nil
	}
	v := *n
	return &v
}

// ClipBytes cuts s to at most limit bytes without splitting a rune.
func ClipBytes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	n := limit
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
