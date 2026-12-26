package command_test

import (
	"context"
	"testing"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
)

// A bound view must keep every optional capability of the transport beneath it,
// or a processor bound to a lane would silently lose per-key claim and listing.
func TestBindKeepsTheKeyedCapabilitiesOfTheTransport(t *testing.T) {
	bound := command.Bind(memory.Open(), "in.conversation")
	if _, ok := bound.(command.KeyClaimer); !ok {
		t.Fatal("a bound view of a key-claiming transport must claim by key")
	}
	if _, ok := bound.(command.KeyWaiter); !ok {
		t.Fatal("a bound view of a key-listing transport must list by key")
	}
}

// waitOnly lists a key's waiting messages but claims nothing by key.
type waitOnly struct {
	command.Transport
}

func (w waitOnly) WaitingKey(_ context.Context, q command.Queue, _ command.Key, _ int) ([]command.Task, error) {
	return []command.Task{{Queue: q}}, nil
}

// A transport that lists by key without claiming by key must keep the listing
// through Bind, never lose it to the KeyClaimer branch.
func TestBindKeepsKeyWaiterWithoutKeyClaimer(t *testing.T) {
	bound := command.Bind(waitOnly{Transport: memory.Open()}, "in.conversation")
	if _, ok := bound.(command.KeyClaimer); ok {
		t.Fatal("the view must not claim by key when the transport does not")
	}
	kw, ok := bound.(command.KeyWaiter)
	if !ok {
		t.Fatal("a bound view of a key-listing transport must list by key")
	}
	got, err := kw.WaitingKey(context.Background(), "ignored", "k", 1)
	if err != nil || len(got) != 1 || got[0].Queue != "in.conversation" {
		t.Fatalf("WaitingKey = %+v, %v, want the lane's queue", got, err)
	}
}
