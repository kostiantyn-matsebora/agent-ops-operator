package cqrstest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

// A handler test is three steps: create the payload, call the magic method,
// assert the result. No wiring, no meta, no context appears in the test.
func TestHandlerTestIsCreateCallAssert(t *testing.T) {
	h := NewCommandHarness(t)
	Register(h, func(n int) (int, error) { return n * 2, nil })

	got, err := Run[int, int](h, 21)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if got != 42 {
		t.Fatalf("got %d, want 42", got)
	}
}

func TestHandlerReceivesPayloadOnly(t *testing.T) {
	h := NewCommandHarness(t)
	Register(h, func(s string) (string, error) { return s, nil })

	got, err := Run[string, string](h, "the payload")
	if err != nil || got != "the payload" {
		t.Fatalf("got %q err %v, want the payload", got, err)
	}
}

func TestHandlerErrorCarriesItsCode(t *testing.T) {
	h := NewCommandHarness(t)
	Register(h, func(struct{}) (struct{}, error) {
		return struct{}{}, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: "gone"}
	})

	_, err := Run[struct{}, struct{}](h, struct{}{})
	var qe *cqrs.Error
	if !errors.As(err, &qe) || qe.Code != cqrs.CodeNotFound {
		t.Fatalf("want not_found cqrs.Error, got %v", err)
	}
}

// The result type must match the call; a mismatch is refused, never panics.
func TestResultTypeMismatchIsRefused(t *testing.T) {
	h := NewCommandHarness(t)
	Register(h, func(n int) (int, error) { return n, nil })

	_, err := Run[int, string](h, 1)
	if err == nil {
		t.Fatal("a result type mismatch must be refused")
	}
}

func TestUnknownTypeIsRefused(t *testing.T) {
	h := NewCommandHarness(t)
	_, err := Run[int, int](h, 1)
	var qe *cqrs.Error
	if !errors.As(err, &qe) || qe.Code != cqrs.CodeNotFound {
		t.Fatalf("want not_found, got %v", err)
	}
}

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
	Register(h, func(n int) (int, error) { seen = append(seen, "handler"); return n, nil })

	if _, err := Run[int, int](h, 1); err != nil {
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

// The framework's async test: Post accepts and returns a handle; dispatch runs
// the registered handler; settle consumes the task. Generic behaviour, tested
// once here, never per command.
func TestPostDispatchSettleIsTheAsyncContract(t *testing.T) {
	h := NewCommandHarness(t)
	ran := false
	Register(h, func(s string) (struct{}, error) { ran = true; return struct{}{}, nil })

	exec, err := Post(h, "work")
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
	if _, err := h.Transport.GetTask(ctx, exec.ID); !errors.Is(err, command.ErrNotFound) {
		t.Fatalf("GetTask of a consumed task = %v, want ErrNotFound", err)
	}
}

func TestPostReturnsAnIdTheStatusIsReadBackBy(t *testing.T) {
	h := NewCommandHarness(t)
	Register(h, func(s string) (struct{}, error) { return struct{}{}, nil })

	exec, err := Post(h, "work")
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	got, err := h.Transport.GetTask(context.Background(), exec.ID)
	if err != nil {
		t.Fatalf("read status by id: %v", err)
	}
	if got.State != command.StateQueued {
		t.Fatalf("task %+v, want queued", got)
	}
}

// Convoy ordering is wired by Route's key extractor: same key serializes,
// different keys run parallel. Generic behaviour, proved once here.
type convoyCmd struct {
	Lane string
	N    int
}

func TestRouteKeyScopesConvoyOrdering(t *testing.T) {
	h := NewCommandHarness(t)
	Register(h, func(c convoyCmd) (struct{}, error) { return struct{}{}, nil })
	Route(h, func(c convoyCmd) string { return c.Lane })

	ctx := context.Background()
	if _, err := Post(h, convoyCmd{Lane: "a", N: 1}); err != nil {
		t.Fatalf("post a1: %v", err)
	}
	if _, err := Post(h, convoyCmd{Lane: "a", N: 2}); err != nil {
		t.Fatalf("post a2: %v", err)
	}
	if _, err := Post(h, convoyCmd{Lane: "b", N: 1}); err != nil {
		t.Fatalf("post b1: %v", err)
	}

	first, err := h.Transport.Claim(ctx, Queue, "tester")
	if err != nil {
		t.Fatalf("claim first: %v", err)
	}
	// A different lane is claimable while lane "a" is in flight.
	second, err := h.Transport.Claim(ctx, Queue, "tester")
	if err != nil {
		t.Fatalf("claim other lane: %v", err)
	}
	if first.Key == second.Key {
		t.Fatalf("two in-flight tasks share a key: %q", first.Key)
	}
	// The second "a" task is blocked behind the first until it settles.
	blockedCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := h.Transport.Claim(blockedCtx, Queue, "tester"); err == nil {
		t.Fatal("the second task of lane a must wait for the first to settle")
	}
}
