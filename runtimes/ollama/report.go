// The run's turns and tool calls, reported with the work result so the
// manager can draw them. The manager never sees a model or a tool call; this
// loop makes every one, so it is the only place either can be counted.
//
// FACTS, never content: a tool's name, how long it ran and how much it
// returned — never its arguments or its output.
package main

import (
	"strings"
	"time"
)

type callLog struct {
	turns []TurnReport
	tools []ToolCallReport
}

func (l *callLog) turn(u *Usage) {
	if u == nil {
		return
	}
	l.turns = append(l.turns, TurnReport{Model: u.Model, TokensIn: u.TokensIn,
		TokensOut: u.TokensOut, StopReason: u.StopReason})
}

func (l *callLog) tool(name string, took time.Duration, resultBytes int) {
	ms, size := took.Milliseconds(), int64(resultBytes)
	l.tools = append(l.tools, ToolCallReport{Tool: name, Server: mcpServerOf(name),
		DurationMs: &ms, ResultBytes: &size})
}

// report returns the calls as made. The host trims them to the published
// bounds, once.
func (l *callLog) report() ([]TurnReport, []ToolCallReport) {
	return l.turns, l.tools
}

// mcpServerOf names the server of an `mcp__<server>__<tool>` name, or "".
func mcpServerOf(name string) string {
	rest, ok := strings.CutPrefix(name, "mcp__")
	if !ok {
		return ""
	}
	server, _, found := strings.Cut(rest, "__")
	if !found {
		return ""
	}
	return server
}
