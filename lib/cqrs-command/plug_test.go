package command_test

import (
	"context"
	"testing"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
)

type plugCommand struct{ Value string }

func TestPlugBindsTheTransportToTheLane(t *testing.T) {
	proc := command.NewProcessor(nil)
	if err := command.Register(proc, func(c plugCommand) (string, error) { return c.Value, nil }); err != nil {
		t.Fatal(err)
	}
	tr := memory.Open()
	command.Plug(proc).Transport(tr).Lane(command.QueueConversation).Apply()

	exec, err := command.Post(proc, plugCommand{Value: "x"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := tr.Claim(context.Background(), command.QueueConversation, "consumer")
	if err != nil {
		t.Fatalf("the plugged lane must hold the posted command: %v", err)
	}
	if task.UID != exec.ID {
		t.Fatalf("claimed task %s, want the posted %s", task.UID, exec.ID)
	}
}

func TestPlugNilTransportLeavesTheProcessorSyncOnly(t *testing.T) {
	proc := command.NewProcessor(nil)
	command.Plug(proc).Transport(nil).Lane(command.QueueConversation).Apply()
	if _, err := command.Post(proc, plugCommand{Value: "x"}); err == nil {
		t.Fatal("a processor with no async transport must refuse Post")
	}
}
