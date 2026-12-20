package cqrstest

import (
	"context"
	"errors"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

// A handler test is three steps: create the command, call the magic method,
// assert the result. No wiring appears in the test.
func TestHandlerTestIsCreateCallAssert(t *testing.T) {
	h := NewCommandHarness(t)
	Register(h, "double", func(n int) (int, error) { return n * 2, nil })

	got, err := Run[int, int](h, cqrs.Command[int]{
		Meta:    cqrs.Meta{Kind: "double", CommandID: "c1"},
		Payload: 21,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if got != 42 {
		t.Fatalf("got %d, want 42", got)
	}
}

// The handler receives the payload only — never the meta. A handler that
// reads its payload proves the meta was stripped before the call.
func TestHandlerReceivesPayloadOnly(t *testing.T) {
	h := NewCommandHarness(t)
	Register(h, "echo", func(s string) (string, error) { return s, nil })

	got, err := Run[string, string](h, cqrs.Command[string]{
		Meta:    cqrs.Meta{Kind: "echo", CommandID: "c1", Key: "k1", CorrelationID: "corr"},
		Payload: "the payload",
	})
	if err != nil || got != "the payload" {
		t.Fatalf("got %q err %v, want the payload", got, err)
	}
}

// A handler's refusal carries its code through to the caller.
func TestHandlerErrorCarriesItsCode(t *testing.T) {
	h := NewCommandHarness(t)
	Register(h, "missing", func(struct{}) (struct{}, error) {
		return struct{}{}, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: "gone"}
	})

	_, err := Run[struct{}, struct{}](h, cqrs.Command[struct{}]{Meta: cqrs.Meta{Kind: "missing"}})
	var qe *cqrs.Error
	if !errors.As(err, &qe) || qe.Code != cqrs.CodeNotFound {
		t.Fatalf("want not_found cqrs.Error, got %v", err)
	}
}

// A type mismatch between the registered handler and the call is refused,
// never panics.
func TestTypeMismatchIsRefusedNotPanics(t *testing.T) {
	h := NewCommandHarness(t)
	Register(h, "intkind", func(n int) (int, error) { return n, nil })

	_, err := Run[string, int](h, cqrs.Command[string]{Meta: cqrs.Meta{Kind: "intkind"}, Payload: "not an int"})
	if err == nil {
		t.Fatal("a payload type mismatch must be refused")
	}
}

// An unregistered kind is refused.
func TestUnknownKindIsRefused(t *testing.T) {
	h := NewCommandHarness(t)
	_, err := Run[int, int](h, cqrs.Command[int]{Meta: cqrs.Meta{Kind: "nope"}, Payload: 1})
	var qe *cqrs.Error
	if !errors.As(err, &qe) || qe.Code != cqrs.CodeNotFound {
		t.Fatalf("want not_found, got %v", err)
	}
}

// Middleware wraps the handler. This is generic infra, tested once here.
func TestMiddlewareWrapsTheHandler(t *testing.T) {
	var seen []string
	trace := func(name string) cqrs.Middleware {
		return func(next cqrs.HandlerFunc) cqrs.HandlerFunc {
			return func(ctx context.Context, req any) (any, error) {
				seen = append(seen, name+":before")
				res, err := next(ctx, req)
				seen = append(seen, name+":after")
				return res, err
			}
		}
	}
	h := NewCommandHarness(t, trace("outer"), trace("inner"))
	Register(h, "k", func(n int) (int, error) { seen = append(seen, "handler"); return n, nil })

	if _, err := Run[int, int](h, cqrs.Command[int]{Meta: cqrs.Meta{Kind: "k"}, Payload: 1}); err != nil {
		t.Fatalf("run: %v", err)
	}
	want := []string{"outer:before", "inner:before", "handler", "inner:after", "outer:after"}
	if len(seen) != len(want) {
		t.Fatalf("middleware order: %v", seen)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("middleware order: %v, want %v", seen, want)
		}
	}
}

// The framework's async test: Post accepts a command and returns a handle;
// dispatch runs the registered handler; settle reaches Succeeded. This generic
// behaviour is tested once here, never per command.
func TestPostDispatchSettleIsTheAsyncContract(t *testing.T) {
	h := NewCommandHarness(t)
	ran := false
	Register(h, command.KindDefault, func(s string) (struct{}, error) { ran = true; return struct{}{}, nil })

	exec, err := Post(h, cqrs.Command[string]{
		Meta:    cqrs.Meta{Kind: command.KindDefault, CommandID: "c1", Key: "k1"},
		Payload: "work",
	})
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	if exec.ID == "" {
		t.Fatal("Post must return an execution id")
	}

	ctx := context.Background()
	task, err := h.Transport.Claim(ctx, Queue, "tester")
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if err := h.Processor.Dispatch(ctx, task); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if !ran {
		t.Fatal("dispatch must run the registered handler")
	}
	if err := h.Transport.Settle(ctx, task.UID, task.Lease.Token); err != nil {
		t.Fatalf("settle: %v", err)
	}
	// A consumed task is absent through any handle; its id stays suppressed
	// for the dedup window only (the append-only contract).
	if _, err := h.Transport.GetTask(ctx, exec.ID); !errors.Is(err, command.ErrNotFound) {
		t.Fatalf("GetTask of a consumed task = %v, want ErrNotFound", err)
	}
}
// Post returns an execution id the caller reads the status back by. Before
// any claim the task is Queued under that id.
func TestPostReturnsAnIdTheStatusIsReadBackBy(t *testing.T) {
	h := NewCommandHarness(t)
	Register(h, command.KindDefault, func(s string) (struct{}, error) { return struct{}{}, nil })

	exec, err := Post(h, cqrs.Command[string]{
		Meta:    cqrs.Meta{Kind: command.KindDefault, CommandID: "c1", Key: "k1"},
		Payload: "work",
	})
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	got, err := h.Transport.GetTask(context.Background(), exec.ID)
	if err != nil {
		t.Fatalf("read status by id: %v", err)
	}
	if got.State != command.StateQueued || got.CommandID != "c1" {
		t.Fatalf("task %+v, want queued under c1", got)
	}
}
