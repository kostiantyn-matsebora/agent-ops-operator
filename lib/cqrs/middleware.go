package cqrs

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// HandlerFunc is the erased handler shape the registries store: a typed
// handler is wrapped into this once, at registration. A middleware wraps
// it, so the same chain runs around a sync handler in the calling process
// and an async handler at consumer dispatch (design D11).
type HandlerFunc func(ctx context.Context, req any) (any, error)

// Middleware wraps a handler. The chain is declared once, at processor
// construction, and applies in order.
type Middleware func(next HandlerFunc) HandlerFunc

// Chain applies mw around h, in order: the first middleware is the
// outermost wrap.
func Chain(mw []Middleware, h HandlerFunc) HandlerFunc {
	for i := len(mw) - 1; i >= 0; i-- {
		h = mw[i](h)
	}
	return h
}

// Recover turns a handler panic into an internal refusal, so one bad
// handler never takes down the process or the consumer goroutine.
func Recover() Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(ctx context.Context, req any) (res any, err error) {
			defer func() {
				if r := recover(); r != nil {
					res = nil
					err = &Error{Code: CodeInternal, Detail: fmt.Sprintf("handler panicked: %v", r)}
				}
			}()
			return next(ctx, req)
		}
	}
}

// Timeout bounds one handler invocation. A handler that overruns has its
// context cancelled; one that ignores the context is left behind and the
// attempt fails with an unavailable code, never waiting for it forever.
func Timeout(d time.Duration) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(ctx context.Context, req any) (any, error) {
			ctx, cancel := context.WithTimeout(ctx, d)
			defer cancel()
			type outcome struct {
				res any
				err error
			}
			done := make(chan outcome, 1)
			go func() {
				r, e := next(ctx, req)
				done <- outcome{r, e}
			}()
			select {
			case o := <-done:
				return o.res, o.err
			case <-ctx.Done():
				return nil, &Error{Code: CodeUnavailable, Detail: fmt.Sprintf("handler timed out after %s", d)}
			}
		}
	}
}

// Log records each command and query invocation through the default slog
// logger: its kind, command id and correlation id (read from the context the
// processor stashed), how long it took, and whether it failed. It is part of
// the default middleware chain; omit it to disable logging.
func Log() Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(ctx context.Context, req any) (any, error) {
			start := time.Now()
			res, err := next(ctx, req)
			attrs := []any{"elapsed", time.Since(start).String(), "failed", err != nil}
			if inv, ok := InvocationFrom(ctx); ok {
				attrs = append(attrs, "kind", string(inv.Kind), "commandId", string(inv.CommandID))
				if inv.CorrelationID != "" {
					attrs = append(attrs, "correlationId", inv.CorrelationID)
				}
			}
			slog.Debug("cqrs handler", attrs...)
			return res, err
		}
	}
}
