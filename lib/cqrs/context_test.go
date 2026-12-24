package cqrs

import (
	"context"
	"errors"
	"testing"
)

func TestInvocationFromReadsWhatWithInvocationStashed(t *testing.T) {
	inv := Invocation{
		Kind:          "widget.create",
		CommandID:     "cmd-1",
		UID:           "uid-1",
		CorrelationID: "corr-1",
		Queue:         "conv",
	}
	ctx := WithInvocation(context.Background(), inv)

	got, ok := InvocationFrom(ctx)
	if !ok {
		t.Fatal("expected an invocation to be found")
	}
	if got != inv {
		t.Fatalf("invocation: got %+v, want %+v", got, inv)
	}
}

func TestInvocationFromReportsFalseWhenNoneWasStashed(t *testing.T) {
	_, ok := InvocationFrom(context.Background())
	if ok {
		t.Fatal("expected no invocation to be found on a bare context")
	}
}

func TestIdempotencyKeyFromReadsWhatWithIdempotencyKeyStashed(t *testing.T) {
	ctx := WithIdempotencyKey(context.Background(), "dedup-key-1")

	got, ok := IdempotencyKeyFrom(ctx)
	if !ok {
		t.Fatal("expected an idempotency key to be found")
	}
	if got != "dedup-key-1" {
		t.Fatalf("idempotency key: got %q, want %q", got, "dedup-key-1")
	}
}

func TestIdempotencyKeyFromReportsFalseWhenAbsentOrEmpty(t *testing.T) {
	if _, ok := IdempotencyKeyFrom(context.Background()); ok {
		t.Fatal("expected no idempotency key on a bare context")
	}
	ctx := WithIdempotencyKey(context.Background(), "")
	if _, ok := IdempotencyKeyFrom(ctx); ok {
		t.Fatal("an empty idempotency key must read as absent")
	}
}

func TestDefaultMiddlewareRecoversAndLogsWithNoCallerSuppliedChain(t *testing.T) {
	mw := DefaultMiddleware()
	if len(mw) != 2 {
		t.Fatalf("default middleware: got %d entries, want 2 (recover, log)", len(mw))
	}

	h := Chain(mw, func(ctx context.Context, req any) (any, error) {
		panic("boom")
	})
	res, err := h(context.Background(), nil)
	if res != nil {
		t.Fatalf("result: %v", res)
	}
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeInternal {
		t.Fatalf("want an internal Error from the recovery entry of the default chain, got %v", err)
	}
}

func TestDefaultMiddlewareLogsAroundASuccessfulHandler(t *testing.T) {
	mw := DefaultMiddleware()
	inv := Invocation{Kind: "widget.create", CommandID: "cmd-2", CorrelationID: "corr-2"}
	ctx := WithInvocation(context.Background(), inv)

	h := Chain(mw, func(ctx context.Context, req any) (any, error) {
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
