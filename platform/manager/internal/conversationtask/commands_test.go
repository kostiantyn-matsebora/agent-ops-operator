package conversationtask

import (
	"encoding/json"
	"testing"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

func TestQueueIsTheLiteralConvQueueName(t *testing.T) {
	if Queue != "conv" {
		t.Fatalf(`Queue = %q, want "conv"`, Queue)
	}
}

// The dedup ids are the exact strings each producer derived before the
// conversion: the queue suppresses a repeat of one inside its window, so a
// drift here would double-run (or swallow) a verb across an upgrade.
func TestIdempotencyKeysAreTheProducersOwnDeterministicIDs(t *testing.T) {
	cases := []struct {
		name string
		cmd  interface{ IdempotencyKey() string }
		want string
	}{
		{"command close", CloseCommand{Conversation: "c", ConversationID: "id1", Reopens: 2, Actor: "op"}, "command-close:c:id1:r2"},
		{"cascade member", CloseCommand{Conversation: "m", Root: "r", CascadeMember: true}, "close-member:m"},
		{"auto close", CloseCommand{Conversation: "c", CloseKind: CloseAuto}, "auto-close:c"},
		{"budget close carries none", CloseCommand{Conversation: "c", CloseKind: CloseBudgetExceeded}, ""},
		{"reopen", ReopenCommand{Conversation: "c", ConversationID: "id1", Reopens: 1}, "command-reopen:c:id1:r1"},
		{"reset context", ResetContextCommand{Conversation: "c", ConversationID: "id1"}, "command-reset-context:c:id1:r0"},
		{"delete with a life", DeleteCommand{Conversation: "c", ConversationID: "id1"}, "delete:c:id1"},
		{"delete without one", DeleteCommand{Conversation: "c"}, "delete:c"},
		{"coordinate close", CloseCoordinatedCommand{Conversation: "t", Caller: "x"}, "coordinate-close:t"},
		{"escalate", EscalateCommand{Conversation: "c"}, "escalate:c"},
	}
	for _, tc := range cases {
		if got := tc.cmd.IdempotencyKey(); got != tc.want {
			t.Errorf("%s: IdempotencyKey = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// RegisterKeys: one conversation's commands share its name as ordering key,
// and a cascade's members and its root share the ROOT's name.
func TestRegisterKeysOrdersByConversationOrByCascadeRoot(t *testing.T) {
	p := command.NewProcessor(nil)
	if err := RegisterKeys(p); err != nil {
		t.Fatal(err)
	}
	for _, c := range []CloseCommand{{Conversation: "member", Root: "root"}, {Conversation: "root"}} {
		if got := orSelf(c.Root, c.Conversation); got != "root" {
			t.Errorf("close %+v keyed %q, want root", c, got)
		}
	}
	if err := RegisterKeys(p); err != nil {
		t.Fatalf("Route replaces an extractor, so registering twice must not fail: %v", err)
	}
}

func TestCommandsRoundTripThroughJSON(t *testing.T) {
	in := CloseCommand{
		Conversation: "c", Root: "r", CloseKind: CloseAuto, Reason: "because", IdleForMS: 1234,
		CascadeMember: true, ConversationID: "id", Reopens: 3, Actor: "operator-1",
	}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out CloseCommand
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out != in {
		t.Fatalf("round trip lost a field: got %+v, want %+v", out, in)
	}
}
