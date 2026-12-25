package inputqueue_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

func item(id, payload string) state.InputItem {
	return state.InputItem{
		ID: id, Type: state.InputReply, Payload: payload, PayloadRef: "",
		Origin:     &state.InputOrigin{Kind: state.OriginChannel, Name: "chan", Sender: "sam"},
		ReceivedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
}

func submit(t *testing.T, q *inputqueue.Queue, conv, id string) {
	t.Helper()
	if err := q.Submit(context.Background(), conv, id, item(id, "text "+id), nil); err != nil {
		t.Fatalf("submit %s: %v", id, err)
	}
}

func TestSubmitKeepsTheInputWhole(t *testing.T) {
	q := &inputqueue.Queue{Bus: memory.Open()}
	submit(t, q, "conv-a", "in-1")

	waiting, err := q.Waiting(context.Background(), "conv-a")
	if err != nil || len(waiting) != 1 {
		t.Fatalf("Waiting = %v, %v, want one input", waiting, err)
	}
	got := waiting[0].Item
	if want := item("in-1", "text in-1"); got.ID != want.ID || got.Type != want.Type || got.Payload != want.Payload ||
		got.Origin == nil || *got.Origin != *want.Origin || !got.ReceivedAt.Equal(want.ReceivedAt) {
		t.Fatalf("input = %+v, want %+v", got, want)
	}
}

func TestTheSameCommandIDLeavesOneInput(t *testing.T) {
	q := &inputqueue.Queue{Bus: memory.Open()}
	submit(t, q, "conv-a", "in-1")
	submit(t, q, "conv-a", "in-1")

	if n, err := q.Pending(context.Background(), "conv-a"); err != nil || n != 1 {
		t.Fatalf("Pending = %d, %v, want one input for one command id", n, err)
	}
}

func TestAConversationSeesOnlyItsOwnInputs(t *testing.T) {
	q := &inputqueue.Queue{Bus: memory.Open()}
	submit(t, q, "conv-a", "in-1")
	submit(t, q, "conv-b", "in-2")

	for conv, want := range map[string]string{"conv-a": "in-1", "conv-b": "in-2"} {
		waiting, err := q.Waiting(context.Background(), conv)
		if err != nil || len(waiting) != 1 || waiting[0].Item.ID != want {
			t.Fatalf("Waiting(%s) = %v, %v, want only %s", conv, waiting, err, want)
		}
	}
}

func TestClaimHandsOutOnlyTheConversationsOwnInputOneAtATime(t *testing.T) {
	q := &inputqueue.Queue{Bus: memory.Open()}
	submit(t, q, "conv-a", "in-1")
	submit(t, q, "conv-a", "in-2")
	submit(t, q, "conv-b", "other")

	got, err := q.Claim(context.Background(), "conv-a", "pod-a")
	if err != nil || got.Item.ID != "in-1" || got.TaskUID == "" || got.ClaimToken == "" {
		t.Fatalf("Claim = %+v, %v, want conv-a's first input under a lease", got, err)
	}
	// One at a time: the second waits for the first to settle.
	idle, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if again, claimErr := q.Claim(idle, "conv-a", "pod-a"); !errors.Is(claimErr, inputqueue.ErrNothing) {
		t.Fatalf("a second claim while one is held = %+v, %v, want nothing", again, claimErr)
	}
	if n, pendErr := q.Pending(context.Background(), "conv-a"); pendErr != nil || n != 1 {
		t.Fatalf("Pending with one held = %d, %v, want only the second", n, pendErr)
	}

	if settleErr := q.Settle(context.Background(), got.TaskUID, got.ClaimToken); settleErr != nil {
		t.Fatal(settleErr)
	}
	if settleErr := q.Settle(context.Background(), got.TaskUID, got.ClaimToken); settleErr != nil {
		t.Fatalf("a retried settle is already done, not an error: %v", settleErr)
	}
	next, err := q.Claim(context.Background(), "conv-a", "pod-a")
	if err != nil || next.Item.ID != "in-2" {
		t.Fatalf("Claim after the settle = %+v, %v, want the second input", next, err)
	}
}

func TestHoldPutsTheInputBackAndNeverDropsIt(t *testing.T) {
	q := &inputqueue.Queue{Bus: memory.Open()}
	submit(t, q, "conv-a", "in-1")
	claimed, err := q.Claim(context.Background(), "conv-a", "pod-a")
	if err != nil {
		t.Fatal(err)
	}
	if holdErr := q.Hold(context.Background(), claimed.TaskUID, claimed.ClaimToken, "context unreachable"); holdErr != nil {
		t.Fatal(holdErr)
	}

	if n, pendErr := q.Pending(context.Background(), "conv-a"); pendErr != nil || n != 1 {
		t.Fatalf("a held input waits again: Pending = %d, %v", n, pendErr)
	}
	// It comes back after the queue's own delay.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	again, err := q.Claim(ctx, "conv-a", "pod-a")
	if err != nil || again.Item.ID != "in-1" {
		t.Fatalf("Claim after a hold = %+v, %v, want the same input", again, err)
	}
}

func TestPurgeRemovesTheWaitingInputsAndFreesTheirCommandIDs(t *testing.T) {
	q := &inputqueue.Queue{Bus: memory.Open()}
	submit(t, q, "conv-a", "in-1")
	submit(t, q, "conv-a", "in-2")
	submit(t, q, "conv-b", "keep")

	if err := q.Purge(context.Background(), "conv-a"); err != nil {
		t.Fatal(err)
	}
	if n, err := q.Pending(context.Background(), "conv-a"); err != nil || n != 0 {
		t.Fatalf("Pending after the purge = %d, %v", n, err)
	}
	if n, err := q.Pending(context.Background(), "conv-b"); err != nil || n != 1 {
		t.Fatalf("another conversation's input was touched: Pending = %d, %v", n, err)
	}
	// A purge is not a settle: the same id is a new input for a new life.
	submit(t, q, "conv-a", "in-1")
	if n, err := q.Pending(context.Background(), "conv-a"); err != nil || n != 1 {
		t.Fatalf("a purged command id must be free again: Pending = %d, %v", n, err)
	}
}

func TestANilQueueHoldsNothing(t *testing.T) {
	var q *inputqueue.Queue
	if n, err := q.Pending(context.Background(), "conv-a"); err != nil || n != 0 {
		t.Fatalf("Pending = %d, %v", n, err)
	}
	if err := q.Purge(context.Background(), "conv-a"); err != nil {
		t.Fatal(err)
	}
	if err := q.Submit(context.Background(), "conv-a", "x", item("x", "y"), nil); err == nil {
		t.Fatal("a submit with no queue must fail loudly, never drop the input")
	}
}
