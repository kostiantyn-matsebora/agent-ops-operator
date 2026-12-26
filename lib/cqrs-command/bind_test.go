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

// renewOnly renews a lease but claims and lists nothing by key.
type renewOnly struct {
	command.Transport
	renewed *string
}

func (r renewOnly) Renew(_ context.Context, uid, _ string) error {
	*r.renewed = uid
	return nil
}

// A transport whose leases are renewable must stay renewable through Bind, or a
// long handler on a bound lane would lose its lease mid-run.
func TestBindKeepsRenewerOfTheTransport(t *testing.T) {
	var renewed string
	bound := command.Bind(renewOnly{Transport: memory.Open(), renewed: &renewed}, "in.conversation")
	r, ok := bound.(command.Renewer)
	if !ok {
		t.Fatal("a bound view of a renewing transport must renew")
	}
	if err := r.Renew(context.Background(), "uid-1", "tok"); err != nil || renewed != "uid-1" {
		t.Fatalf("Renew = %v, renewed %q, want it passed through", err, renewed)
	}
	if _, ok := bound.(command.KeyClaimer); ok {
		t.Fatal("the view must not claim by key when the transport does not")
	}
}

// renewKeyed is every optional capability at once.
type renewKeyed struct {
	command.Transport
	command.KeyClaimer
	command.KeyWaiter
}

func (renewKeyed) Renew(context.Context, string, string) error { return nil }

func TestBindKeepsRenewerBesideTheKeyedCapabilities(t *testing.T) {
	m := memory.Open()
	bound := command.Bind(renewKeyed{Transport: m, KeyClaimer: m.(command.KeyClaimer), KeyWaiter: m.(command.KeyWaiter)}, "in.conversation")
	if _, ok := bound.(command.Renewer); !ok {
		t.Fatal("renewer lost beside the keyed capabilities")
	}
	if _, ok := bound.(command.KeyClaimer); !ok {
		t.Fatal("key claiming lost beside the renewer")
	}
	if _, ok := bound.(command.KeyWaiter); !ok {
		t.Fatal("key listing lost beside the renewer")
	}
}

func TestBindOffersNoRenewerWhenTheTransportHasNone(t *testing.T) {
	if _, ok := command.Bind(memory.Open(), "in.conversation").(command.Renewer); ok {
		t.Fatal("the view must not renew when the transport does not")
	}
}
