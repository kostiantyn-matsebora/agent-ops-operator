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
	if err := command.Register(p, func(int) (int, error) { return 0, nil }); err != nil {
		t.Fatalf("register: %v", err)
	}
	_, err := command.Post(p, 1)
	var qe *cqrs.Error
	if !errors.As(err, &qe) || qe.Code != cqrs.CodeUnavailable {
		t.Fatalf("want unavailable, got %v", err)
	}
}

func TestDuplicateTypeIsRefused(t *testing.T) {
	p := command.NewProcessor(nil)
	if err := command.Register(p, func(int) (int, error) { return 0, nil }); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := command.Register(p, func(int) (int, error) { return 1, nil }); err == nil {
		t.Fatal("a type registers once")
	}
}

func TestRegisterNilHandlerIsRefused(t *testing.T) {
	p := command.NewProcessor(nil)
	if err := command.Register[int, int](p, nil); err == nil {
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
	if err := command.Register(p, func(n int) (int, error) { got = n * 2; return got, nil }); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := p.Dispatch(context.Background(), command.Task{Kind: "int", Payload: []byte(`21`)}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if got != 42 {
		t.Fatalf("handler saw %d, want 42", got)
	}
}

func TestDispatchBadPayloadIsInvalidCommand(t *testing.T) {
	p := command.NewProcessor(memory.Open())
	if err := command.Register(p, func(n int) (int, error) { return n, nil }); err != nil {
		t.Fatalf("register: %v", err)
	}
	err := p.Dispatch(context.Background(), command.Task{Kind: "int", Payload: []byte(`"not an int"`)})
	var qe *cqrs.Error
	if !errors.As(err, &qe) || qe.Code != cqrs.CodeInvalidCommand {
		t.Fatalf("want invalid_command, got %v", err)
	}
}

func TestSendWorksWithTheTransportStopped(t *testing.T) {
	p := command.NewProcessor(nil)
	if err := command.Register(p, func(n int) (int, error) { return n + 1, nil }); err != nil {
		t.Fatalf("register: %v", err)
	}
	got, err := command.Send[int, int](p, 1)
	if err != nil || got != 2 {
		t.Fatalf("got %d err %v, want 2", got, err)
	}
}

func TestSendTwiceRunsTwice(t *testing.T) {
	p := command.NewProcessor(nil)
	runs := 0
	if err := command.Register(p, func(n int) (int, error) { runs++; return n, nil }); err != nil {
		t.Fatalf("register: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := command.Send[int, int](p, 1); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	if runs != 2 {
		t.Fatalf("handler ran %d times, want 2 (sync is not deduplicated)", runs)
	}
}