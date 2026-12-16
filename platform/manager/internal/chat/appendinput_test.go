package chat

import (
	"context"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// TestRouterAppendInputSubmitsToTheQueueNotTheRecord is task 3.1's own
// verify line for router.go's own lane (the addressed-reply/general-chat
// path, as opposed to internal/signalroute's own appendInput): one call
// finds exactly one waiting input on "in.conversation", never a record
// append (design conversation-inputs-on-convoy-queues D1/D2).
func TestRouterAppendInputSubmitsToTheQueueNotTheRecord(t *testing.T) {
	ctx := context.Background()
	r, _, _ := closeFixture(t)
	if _, _, err := r.Conversations.Create(ctx, state.Key("root-append"), state.ConversationRecord{Name: "root-append"}); err != nil {
		t.Fatal(err)
	}
	conv := recOf(t, r.Conversations, "root-append")

	if err := r.appendInput(ctx, conv, state.InputItem{ID: "in-1", Type: state.InputReply, Payload: "go on"}); err != nil {
		t.Fatal(err)
	}

	queued, err := convinput.Waiting(ctx, r.Bus, "root-append")
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 1 || queued[0].ID != "in-1" {
		t.Fatalf("one waiting input expected, got %+v", queued)
	}

	got := recOf(t, r.Conversations, "root-append")
	if len(got.Inputs) != 0 { //nolint:staticcheck // asserting the deprecated field stays empty is the point of this test
		t.Fatalf("appendInput must never append to the record's own Inputs field, got %+v", got.Inputs) //nolint:staticcheck // same assertion
	}
}

// TestRouterAppendInputDedupsOnTheInputID is design D9: router.go's own
// lane dedupes on the input's own id (never random the way a signal's is),
// so a genuine duplicate delivery of the SAME id must leave exactly one
// queued message on the bus.
func TestRouterAppendInputDedupsOnTheInputID(t *testing.T) {
	ctx := context.Background()
	r, _, _ := closeFixture(t)
	if _, _, err := r.Conversations.Create(ctx, state.Key("root-dedup"), state.ConversationRecord{Name: "root-dedup"}); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ {
		conv := recOf(t, r.Conversations, "root-dedup")
		if err := r.appendInput(ctx, conv, state.InputItem{ID: "in-dup", Type: state.InputReply, Payload: "go on"}); err != nil {
			t.Fatal(err)
		}
	}

	queued, err := convinput.Waiting(ctx, r.Bus, "root-dedup")
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 1 {
		t.Fatalf("the same input id submitted twice must leave exactly one queued input, got %d: %+v", len(queued), queued)
	}
}
