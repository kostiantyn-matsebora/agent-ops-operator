package cqrs

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRecoverTurnsAPanicIntoAnInternalRefusal(t *testing.T) {
	h := Chain([]Middleware{Recover()}, func(ctx context.Context, req any) (any, error) {
		panic("boom")
	})
	res, err := h(context.Background(), nil)
	if res != nil {
		t.Fatalf("result: %v", res)
	}
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeInternal {
		t.Fatalf("want an internal Error, got %v", err)
	}
}

func TestTimeoutFailsAnOverrunningHandler(t *testing.T) {
	h := Chain([]Middleware{Timeout(10 * time.Millisecond)}, func(ctx context.Context, req any) (any, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	_, err := h(context.Background(), nil)
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeUnavailable {
		t.Fatalf("want an unavailable Error, got %v", err)
	}
}

func TestLogRunsAroundASuccessfulHandlerAndReadsTheStashedInvocation(t *testing.T) {
	inv := Invocation{Kind: "widget.create", CommandID: "cmd-log-1", CorrelationID: "corr-log-1"}
	ctx := WithInvocation(context.Background(), inv)

	h := Chain([]Middleware{Log()}, func(ctx context.Context, req any) (any, error) {
		return "ok", nil
	})
	res, err := h(ctx, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res != "ok" {
		t.Fatalf("result: %v", res)
	}
}

func TestLogPassesThroughAFailingHandlersErrorWithNoStashedInvocation(t *testing.T) {
	want := &Error{Code: CodeNotFound, Detail: "missing"}
	h := Chain([]Middleware{Log()}, func(ctx context.Context, req any) (any, error) {
		return nil, want
	})
	res, err := h(context.Background(), nil)
	if res != nil {
		t.Fatalf("result: %v", res)
	}
	var e *Error
	if !errors.As(err, &e) || e != want {
		t.Fatalf("want the handler's own error passed through, got %v", err)
	}
}

func TestChainAppliesInOrder(t *testing.T) {
	var order []string
	mw := func(name string) Middleware {
		return func(next HandlerFunc) HandlerFunc {
			return func(ctx context.Context, req any) (any, error) {
				order = append(order, name)
				return next(ctx, req)
			}
		}
	}
	h := Chain([]Middleware{mw("first"), mw("second")}, func(ctx context.Context, req any) (any, error) {
		order = append(order, "handler")
		return "ok", nil
	})
	if _, err := h(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if len(order) != 3 || order[0] != "first" || order[1] != "second" || order[2] != "handler" {
		t.Fatalf("order: %v", order)
	}
}
