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

func TestRegisterWithContextPropagatesTheDispatchContext(t *testing.T) {
	p := command.NewProcessor(memory.Open())
	type ctxKey struct{}
	var seen context.Context
	if err := command.RegisterWithContext(p, func(ctx context.Context, n int) (int, error) {
		seen = ctx
		return n, nil
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	ctx := context.WithValue(context.Background(), ctxKey{}, "marker")
	if err := p.Dispatch(ctx, command.Task{Kind: "int", Payload: []byte(`7`)}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if seen == nil || seen.Value(ctxKey{}) != "marker" {
		t.Fatal("the ctx handler did not receive the dispatch context")
	}
}

func TestRegisterWithContextNilHandlerIsRefused(t *testing.T) {
	p := command.NewProcessor(nil)
	if err := command.RegisterWithContext[int, int](p, nil); err == nil {
		t.Fatal("a nil ctx handler must be refused")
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
func TestAcceptStampsOneInvocationAcrossABatchInOrder(t *testing.T) {
	tr := memory.Open()
	execs, err := command.Accept(context.Background(), tr,
		command.SubmitRequest{Queue: "conv", Kind: "k", CommandID: "c1", Key: "root", Payload: []byte(`{}`)},
		command.SubmitRequest{Queue: "conv", Kind: "k", CommandID: "c2", Key: "root", Payload: []byte(`{}`)},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(execs) != 2 || execs[0].ID == execs[1].ID {
		t.Fatalf("want two distinct executions, got %v", execs)
	}
	if execs[0].InvocationID == "" || execs[0].InvocationID != execs[1].InvocationID {
		t.Fatalf("one invocation tag across the batch: %v", execs)
	}
	task, err := tr.GetTask(context.Background(), execs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.InvocationID != execs[0].InvocationID {
		t.Fatalf("task invocation %q, want %q", task.InvocationID, execs[0].InvocationID)
	}
}

func TestAcceptPartialFailureReturnsAcceptedAndError(t *testing.T) {
	tr := memory.Open()
	execs, err := command.Accept(context.Background(), tr,
		command.SubmitRequest{Queue: "conv", Kind: "k", CommandID: "c1", Key: "root", Payload: []byte(`{}`)},
		command.SubmitRequest{Queue: "conv", Kind: "k", Key: "root", Payload: []byte(`{}`)}, // missing CommandID
	)
	if err == nil {
		t.Fatal("want an error for the request missing its CommandID")
	}
	if len(execs) != 1 {
		t.Fatalf("the first request was accepted before the failure: %v", execs)
	}
}
