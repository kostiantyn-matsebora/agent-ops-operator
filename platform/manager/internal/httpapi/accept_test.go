package httpapi

import (
	"context"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversationtask"
)

func TestAcceptCommandsStampsOneInvocationIDAcrossABatch(t *testing.T) {
	s, _, _ := busServer(t)
	resp, err := s.acceptCommands(context.Background(),
		command.SubmitRequest{Queue: ConversationQueue, CommandID: "c1", Key: "root",
			Payload: conversationtask.Payload{Verb: conversationtask.VerbDelete, Conversation: "a"}.Encode()},
		command.SubmitRequest{Queue: ConversationQueue, CommandID: "c2", Key: "root",
			Payload: conversationtask.Payload{Verb: conversationtask.VerbDelete, Conversation: "root"}.Encode()},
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
	// the first one back.
	task, err := s.Transport.GetTask(context.Background(), resp.TaskIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	if task.InvocationID != resp.InvocationID {
		t.Fatalf("task.InvocationID = %q, want %q", task.InvocationID, resp.InvocationID)
	}
}

// A CommandID missing is a producer bug, not a transient failure — Submit's
// own ErrInvalidRequest surfaces rather than being swallowed.
func TestAcceptCommandsPropagatesASubmitFailure(t *testing.T) {
	s, _, _ := busServer(t)
	if _, err := s.acceptCommands(context.Background(),
		command.SubmitRequest{Queue: ConversationQueue, Key: "root", Payload: []byte("{}")}); err == nil {
		t.Fatal("want an error for a request missing its CommandID")
	}
}
