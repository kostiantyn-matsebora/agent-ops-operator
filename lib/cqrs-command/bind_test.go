package command_test

import (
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
