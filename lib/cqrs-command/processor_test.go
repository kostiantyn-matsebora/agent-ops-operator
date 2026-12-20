package command_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
)

func TestPostWithoutTransportIsUnavailable(t *testing.T) {
	p := command.NewProcessor(nil)
	if err := command.Register(p, "k", "conv", func(int) (int, error) { return 0, nil }); err != nil {
		t.Fatalf("register: %v", err)
	}
	_, err := command.Post(p, context.Background(), cqrs.Command[int]{Meta: cqrs.Meta{Kind: "k"}, Payload: 1})
	var qe *cqrs.Error
	if !errors.As(err, &qe) || qe.Code != cqrs.CodeUnavailable {
		t.Fatalf("want unavailable, got %v", err)
	}
}

func TestDuplicateKindIsRefused(t *testing.T) {
	p := command.NewProcessor(nil)
	if err := command.Register(p, "k", "conv", func(int) (int, error) { return 0, nil }); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := command.Register(p, "k", "conv", func(int) (int, error) { return 1, nil }); err == nil {
		t.Fatal("a kind registers once")
	}
}

func TestRegisterNilHandlerIsRefused(t *testing.T) {
	p := command.NewProcessor(nil)
	if err := command.Register[int, int](p, "k", "conv", nil); err == nil {
		t.Fatal("a registration needs a handler")
	}
}

func TestDispatchUnknownKindIsRefused(t *testing.T) {
	p := command.NewProcessor(memory.Open())
	err := p.Dispatch(context.Background(), command.Task{Kind: "nope", Payload: []byte(`1`)})
	var qe *cqrs.Error
	if !errors.As(err, &qe) || qe.Code != cqrs.CodeNotFound {
		t.Fatalf("want not_found, got %v", err)
	}
}

func TestDispatchUnmarshalsAndRunsTheHandler(t *testing.T) {
	p := command.NewProcessor(memory.Open())
	got := 0
	if err := command.Register(p, "double", "conv", func(n int) (int, error) { got = n * 2; return got, nil }); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := p.Dispatch(context.Background(), command.Task{Kind: "double", Payload: []byte(`21`)}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if got != 42 {
		t.Fatalf("handler saw %d, want 42", got)
	}
}

func TestDispatchBadPayloadIsInvalidCommand(t *testing.T) {
	p := command.NewProcessor(memory.Open())
	if err := command.Register(p, "intkind", "conv", func(n int) (int, error) { return n, nil }); err != nil {
		t.Fatalf("register: %v", err)
	}
	err := p.Dispatch(context.Background(), command.Task{Kind: "intkind", Payload: []byte(`"not an int"`)})
	var qe *cqrs.Error
	if !errors.As(err, &qe) || qe.Code != cqrs.CodeInvalidCommand {
		t.Fatalf("want invalid_command, got %v", err)
	}
}
// Send runs in the calling process and never touches the async transport, so
// it works with the transport stopped (nil).
func TestSendWorksWithTheTransportStopped(t *testing.T) {
	p := command.NewProcessor(nil)
	if err := command.Register(p, "k", "conv", func(n int) (int, error) { return n + 1, nil }); err != nil {
		t.Fatalf("register: %v", err)
	}
	got, err := command.Send[int, int](p, context.Background(), cqrs.Command[int]{Meta: cqrs.Meta{Kind: "k"}, Payload: 1})
	if err != nil || got != 2 {
		t.Fatalf("got %d err %v, want 2", got, err)
	}
}

// A sync command is not deduplicated: sending twice with the same id runs the
// handler twice.
func TestSendTwiceWithSameIdRunsTwice(t *testing.T) {
	p := command.NewProcessor(nil)
	runs := 0
	if err := command.Register(p, "k", "conv", func(n int) (int, error) { runs++; return n, nil }); err != nil {
		t.Fatalf("register: %v", err)
	}
	cmd := cqrs.Command[int]{Meta: cqrs.Meta{Kind: "k", CommandID: "same"}, Payload: 1}
	for i := 0; i < 2; i++ {
		if _, err := command.Send[int, int](p, context.Background(), cmd); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	if runs != 2 {
		t.Fatalf("handler ran %d times, want 2 (sync is not deduplicated)", runs)
	}
}
