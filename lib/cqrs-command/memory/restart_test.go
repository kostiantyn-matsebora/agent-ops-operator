package memory_test

import (
	"context"
	"testing"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
)

// The memory backend declares that inputs do not survive a restart, and a
// restart (a new Backing: the process's heap gone, where a second handle on the same one would still see them) finds none of them.
func TestInputsDoNotSurviveARestart(t *testing.T) {
	if memory.InputsSurviveRestart {
		t.Fatalf("memory.InputsSurviveRestart = true, but the backend keeps its tasks in one process's heap")
	}
	ctx := context.Background()
	backing := memory.New()
	before := backing.Transport()
	task, err := before.Submit(ctx, command.SubmitRequest{Queue: command.QueueConversationInput, CommandID: "c1", Key: "conv-a"})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	// A restart is a new process: a new Backing, none of the old heap. Reading
	// the one Backing through a second handle would still see the task.
	if _, err := backing.Transport().GetTask(ctx, task.UID); err != nil {
		t.Fatalf("a second handle on the same Backing lost the task: %v", err)
	}
	after := memory.New().Transport()
	if _, err := after.GetTask(ctx, task.UID); err == nil {
		t.Fatalf("an input submitted before the restart was found after it")
	}
	idle, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if got, err := after.(command.KeyClaimer).ClaimKey(idle, command.QueueConversationInput, "conv-a", "pod"); err == nil {
		t.Fatalf("a restart left an input to claim: %+v", got)
	}
}
