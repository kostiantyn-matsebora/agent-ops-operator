package runtimehost

import (
	"strings"
	"testing"
)

func ptr(n int64) *int64 { return &n }

func TestTrimBoundsEveryPublishedField(t *testing.T) {
	long := strings.Repeat("x", MaxField+9)
	var turns []TurnReport
	var calls []ToolCallReport
	for i := 0; i < MaxTurns+3; i++ {
		turns = append(turns, TurnReport{
			Model: long, StopReason: long, TokensIn: ptr(-1), TokensOut: ptr(7),
			CacheReadTokens: ptr(4), CacheCreationTokens: ptr(-2),
		})
		calls = append(calls, ToolCallReport{Tool: long, Server: long, DurationMs: ptr(-5), ResultBytes: ptr(3)})
	}
	in := Report{Status: "succeeded", Result: strings.Repeat("r", MaxResult+10), Brief: strings.Repeat("b", MaxBrief+10), Turns: turns, ToolCalls: calls}

	got := in.Trim()

	if len(got.Result) != MaxResult || len(got.Brief) != MaxBrief {
		t.Errorf("result=%d brief=%d", len(got.Result), len(got.Brief))
	}
	if len(got.Turns) != MaxTurns || len(got.ToolCalls) != MaxToolCalls {
		t.Fatalf("turns=%d calls=%d", len(got.Turns), len(got.ToolCalls))
	}
	turn, call := got.Turns[0], got.ToolCalls[0]
	if len(turn.Model) != MaxField || len(turn.StopReason) != MaxField || len(call.Tool) != MaxField || len(call.Server) != MaxField {
		t.Errorf("string fields not clipped: %+v %+v", turn, call)
	}
	if turn.TokensIn != nil || call.DurationMs != nil {
		t.Errorf("a negative count must be dropped: %+v %+v", turn, call)
	}
	if turn.TokensOut == nil || *turn.TokensOut != 7 || call.ResultBytes == nil || *call.ResultBytes != 3 {
		t.Errorf("a valid count must survive: %+v %+v", turn, call)
	}
	if turn.CacheReadTokens == nil || *turn.CacheReadTokens != 4 {
		t.Errorf("cacheReadTokens must survive: %+v", turn)
	}
	if turn.CacheCreationTokens != nil {
		t.Errorf("a negative cacheCreationTokens must be dropped: %+v", turn)
	}
	if len(in.Turns) != MaxTurns+3 || in.Turns[0].TokensIn == nil {
		t.Error("Trim must not mutate its receiver")
	}
}

func TestTrimLeavesAReportWithinBoundsAlone(t *testing.T) {
	code := int32(0)
	in := Report{Status: "succeeded", ExitCode: &code, Result: "ok", RuntimeContextID: "c1", Continuity: "new"}
	got := in.Trim()
	if got.Status != "succeeded" || got.Result != "ok" || got.RuntimeContextID != "c1" || got.ExitCode == nil || got.Turns != nil || got.ToolCalls != nil {
		t.Fatalf("%+v", got)
	}
}

func TestClipBytes(t *testing.T) {
	for _, tc := range []struct {
		name, in string
		limit    int
		want     string
	}{
		{"within", "abc", 3, "abc"},
		{"ascii cut", "abcdef", 4, "abcd"},
		{"never splits a rune", "aé", 2, "a"},
		{"rune that fits", "aé", 3, "aé"},
		{"zero", "abc", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClipBytes(tc.in, tc.limit); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestTrimLeavesTheReportsOwnStringFieldsUnbounded(t *testing.T) {
	long := strings.Repeat("x", MaxField+9)
	got := Report{Status: long, RuntimeContextID: long, Continuity: long, ContinuityReason: long}.Trim()
	for name, v := range map[string]string{"status": got.Status, "runtimeContextId": got.RuntimeContextID, "continuity": got.Continuity, "continuityReason": got.ContinuityReason} {
		if len(v) != len(long) {
			t.Errorf("%s is %d bytes, want %d (no bound)", name, len(v), len(long))
		}
	}
}
