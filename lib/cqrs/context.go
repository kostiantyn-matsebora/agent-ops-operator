package cqrs

import "context"

// Invocation is the meta the processor stashes into the context before it
// runs the handler chain. Middleware reads it (logging, tracing). A pure
// handler receives the payload only; a RegisterWithContext handler may read
// it from the ctx — the task UID, for instance, names a signalId-less Signal
// idempotently. This is the generic infra split: the processor owns the meta
// (D11/D12).
type Invocation struct {
	Kind          Kind
	CommandID     CommandID
	UID           string
	CorrelationID string
	Queue         Queue
}

type invocationKey struct{}

// WithInvocation stashes the invocation meta into the context.
func WithInvocation(ctx context.Context, inv Invocation) context.Context {
	return context.WithValue(ctx, invocationKey{}, inv)
}

// InvocationFrom reads the invocation meta a processor stashed. The second
// result is false when none was stashed.
func InvocationFrom(ctx context.Context) (Invocation, bool) {
	inv, ok := ctx.Value(invocationKey{}).(Invocation)
	return inv, ok
}

type idempotencyKey struct{}

// WithIdempotencyKey stashes the transport's idempotency key — the dedup
// command id a caller repeats. The processor uses it as the CommandID when
// present, else generates one (design D16: the command id comes from the
// transport).
func WithIdempotencyKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, idempotencyKey{}, key)
}

// IdempotencyKeyFrom reads the transport's idempotency key, if any.
func IdempotencyKeyFrom(ctx context.Context) (string, bool) {
	key, ok := ctx.Value(idempotencyKey{}).(string)
	return key, ok && key != ""
}

// DefaultMiddleware is the chain a processor installs when the caller supplies
// none: recovery so one bad handler never takes down the process, and logging
// of every command and query. Supplying a chain replaces this default — omit
// Log to disable logging.
func DefaultMiddleware() []Middleware {
	return []Middleware{Recover(), Log()}
}
