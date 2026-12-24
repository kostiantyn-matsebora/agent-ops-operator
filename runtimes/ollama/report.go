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
	"unicode/utf8"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/workclient"
)

type callLog struct {
	turns []workclient.TurnReport
	tools []workclient.ToolCallReport
}

func (l *callLog) turn(u *Usage) {
	if u == nil {
		return
	}
	l.turns = append(l.turns, workclient.TurnReport{Model: clip(u.Model), TokensIn: u.TokensIn,
		TokensOut: u.TokensOut, StopReason: clip(u.StopReason)})
}

func (l *callLog) tool(name string, took time.Duration, resultBytes int) {
	ms, size := took.Milliseconds(), int64(resultBytes)
	l.tools = append(l.tools, workclient.ToolCallReport{Tool: clip(name), Server: clip(mcpServerOf(name)),
		DurationMs: &ms, ResultBytes: &size})
}

func (l *callLog) report() ([]workclient.TurnReport, []workclient.ToolCallReport) {
	turns, tools := l.turns, l.tools
	if len(turns) > workclient.MaxReportedTurns {
		turns = turns[:workclient.MaxReportedTurns]
	}
	if len(tools) > workclient.MaxReportedToolCalls {
		tools = tools[:workclient.MaxReportedToolCalls]
	}
	return turns, tools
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

func clip(s string) string {
	if len(s) <= workclient.MaxReportedField {
		return s
	}
	n := workclient.MaxReportedField
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
