package nats

import (
	"context"
	"fmt"
	"time"
)

// OpenWhenReady retries Open until it succeeds or the wait elapses — a
// forming cluster cannot place a replicated bucket yet, so the first Open
// may fail transiently. Each attempt is bounded on its own (attemptTimeout),
// so a request the server never answers costs one attempt, not the whole
// wait. A non-positive timeout waits without an overall deadline; a
// non-positive attemptTimeout leaves each attempt unbounded. interval is the
// pause between attempts.
//
//nolint:revive // argument-limit: a published signature the applications and their tests already call
func OpenWhenReady(ctx context.Context, conn *Conn, scope string, timeout, interval, attemptTimeout time.Duration, opts ...Option) (*Transport, error) {
	deadline, cancel := waitContext(ctx, timeout)
	defer cancel()
	for {
		actx := deadline
		var cancelAttempt context.CancelFunc
		if attemptTimeout > 0 {
			actx, cancelAttempt = context.WithTimeout(deadline, attemptTimeout)
		}
		bus, err := Open(actx, conn, scope, opts...)
		if cancelAttempt != nil {
			cancelAttempt()
		}
		if err == nil {
			return bus, nil
		}
		select {
		case <-deadline.Done():
			return nil, fmt.Errorf("%w (last attempt: %w)", deadline.Err(), err)
		case <-time.After(interval):
		}
	}
}

func waitContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout > 0 {
		return context.WithTimeout(ctx, timeout)
	}
	return context.WithCancel(ctx)
}
