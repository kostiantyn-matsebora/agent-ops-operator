package state

import (
	"testing"
	"time"
)

func TestResetForInputOpensAFreshWindow(t *testing.T) {
	created := time.Date(2026, 12, 9, 6, 42, 0, 0, time.UTC)
	old := created.Add(2 * time.Hour)
	now := created.Add(40 * time.Hour)
	b := &ConversationBudget{
		MaxTurns: 10, Turns: 7, AgentsInvoked: 3, Deadline: &old, DeadlineWindow: 2 * time.Hour,
	}

	b.ResetForInput(now, created)

	if b.Turns != 0 {
		t.Fatalf("turns must restart from zero, got %d", b.Turns)
	}
	if b.AgentsInvoked != 3 {
		t.Fatalf("agentsInvoked is a lifetime count and must survive a reset, got %d", b.AgentsInvoked)
	}
	if want := now.Add(2 * time.Hour); !b.Deadline.Equal(want) {
		t.Fatalf("deadline must move to input + window, want %v got %v", want, b.Deadline)
	}
	if b.WindowStart == nil || !b.WindowStart.Equal(now) {
		t.Fatalf("the window must open at the input, got %v", b.WindowStart)
	}
}

func TestResetForInputDerivesAWindowForARecordThatHasNone(t *testing.T) {
	created := time.Date(2026, 12, 9, 6, 42, 0, 0, time.UTC)
	old := created.Add(90 * time.Minute)
	now := created.Add(40 * time.Hour)
	b := &ConversationBudget{Deadline: &old}

	b.ResetForInput(now, created)

	if want := now.Add(90 * time.Minute); !b.Deadline.Equal(want) {
		t.Fatalf("the window is taken from creation to the old deadline, want %v got %v", want, b.Deadline)
	}
}

func TestResetForInputLeavesAnUnsetDeadlineUnset(t *testing.T) {
	b := &ConversationBudget{MaxTurns: 3, Turns: 2}
	b.ResetForInput(time.Now(), time.Now().Add(-time.Hour))
	if b.Deadline != nil || b.Turns != 0 {
		t.Fatalf("no deadline stays none, turns reset: %+v", b)
	}
}

func TestEscalatedThisWindow(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 6, 0, 0, 0, time.UTC)
	before, after := t0.Add(-time.Minute), t0.Add(time.Minute)
	cases := []struct {
		name string
		rec  ConversationRecord
		want bool
	}{
		{"never escalated", ConversationRecord{Budget: &ConversationBudget{WindowStart: &t0}}, false},
		{"escalated before the window opened", ConversationRecord{EscalatedAt: &before, Budget: &ConversationBudget{WindowStart: &t0}}, false},
		{"escalated inside the window", ConversationRecord{EscalatedAt: &after, Budget: &ConversationBudget{WindowStart: &t0}}, true},
		{"a record with no window start counts any escalation", ConversationRecord{EscalatedAt: &before, Budget: &ConversationBudget{}}, true},
		{"a conversation with no budget counts any escalation", ConversationRecord{EscalatedAt: &before}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.rec.EscalatedThisWindow(); got != tc.want {
				t.Fatalf("want %v got %v", tc.want, got)
			}
		})
	}
}
