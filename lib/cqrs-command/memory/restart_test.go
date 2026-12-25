package memory_test

import (
	"context"
	"testing"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
)

// The memory backend declares that inputs do not survive a restart, and a
// restart (a new Backing: the process's heap gone) finds none of them.
func TestInputsDoNotSurviveARestart(t *testing.T) {
	if memory.InputsSurviveRestart {
		t.Fatalf("memory.InputsSurviveRestart = true, but the backend keeps its tasks in one process's heap")
	}
	ctx := context.Background()
	before := memory.Open()
	task, err := before.Submit(ctx, command.SubmitRequest{Queue: command.QueueConversationInput, CommandID: "c1", Key: "conv-a"})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	after := memory.Open() // the restart
	if _, err := after.GetTask(ctx, task.UID); err == nil {
		t.Fatalf("an input submitted before the restart was found after it")
	}
	idle, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if got, err := after.(command.KeyClaimer).ClaimKey(idle, command.QueueConversationInput, "conv-a", "pod"); err == nil {
		t.Fatalf("a restart left an input to claim: %+v", got)
	}
}
