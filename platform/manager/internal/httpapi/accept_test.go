package httpapi

import (
	"context"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler/conversationtask"
)

func TestPostCommandsStampsOneInvocationIDAcrossABatch(t *testing.T) {
	s, _, _ := busServer(t)
	resp, err := s.postCommands(context.Background(),
		conversationtask.DeleteCommand{Conversation: "a", Root: "root"},
		conversationtask.DeleteCommand{Conversation: "root", Root: "root"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if resp.InvocationID == "" {
		t.Fatal("want a non-empty invocationId")
	}
	if len(resp.TaskIDs) != 2 || resp.TaskIDs[0] == "" || resp.TaskIDs[1] == "" || resp.TaskIDs[0] == resp.TaskIDs[1] {
		t.Fatalf("want two distinct non-empty taskIds, got %v", resp.TaskIDs)
	}
	// Submitted tasks actually carry that invocationId — verified by reading
	// the first one back — and each the deterministic dedup id and ordering
	// key its command declares.
	for i, want := range []struct{ id, key string }{{"delete:a", "root"}, {"delete:root", "root"}} {
		task, err := s.Transport.GetTask(context.Background(), resp.TaskIDs[i])
		if err != nil {
			t.Fatal(err)
		}
		if task.InvocationID != resp.InvocationID {
			t.Fatalf("task.InvocationID = %q, want %q", task.InvocationID, resp.InvocationID)
		}
		if string(task.CommandID) != want.id || string(task.Key) != want.key {
			t.Fatalf("task %d = id %q key %q, want id %q key %q", i, task.CommandID, task.Key, want.id, want.key)
		}
	}
}

// A repeated dedup id inside the window is suppressed by the queue, not
// performed twice: the second post answers with the first's task.
func TestPostCommandsDeduplicatesARepeatedCommandByItsOwnID(t *testing.T) {
	s, _, _ := busServer(t)
	first, err := s.postCommands(context.Background(), conversationtask.ReopenCommand{Conversation: "c", ConversationID: "id1", Reopens: 1})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.postCommands(context.Background(), conversationtask.ReopenCommand{Conversation: "c", ConversationID: "id1", Reopens: 1})
	if err != nil {
		t.Fatal(err)
	}
	if first.TaskIDs[0] != second.TaskIDs[0] {
		t.Fatalf("a repeat of command-reopen:c:id1:r1 must answer with the first task, got %v then %v", first.TaskIDs, second.TaskIDs)
	}
}

// A command no handler is registered for is a producer bug, not a transient
// failure — the processor's own refusal surfaces rather than being swallowed.
func TestPostCommandsRefusesAnUnregisteredCommand(t *testing.T) {
	s, _, _ := busServer(t)
	type stranger struct{}
	if _, err := s.postCommands(context.Background(), stranger{}); err == nil {
		t.Fatal("want an error for a command type nothing registered")
	}
}
