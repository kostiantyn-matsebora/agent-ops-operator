package main

import (
	"context"
	"fmt"
	"time"
)

// clock is the consumer's only source of time, so a test drives hours of
// supervision in microseconds instead of sleeping.
//
// Sleep and After differ on purpose. Sleep blocks the caller for a span and a
// fake may simply advance virtual time. After is a deadline other work races
// against (the idle exit), and a fake fires it only when its time is reached.
type clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

func (realClock) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("sleep interrupted: %w", err)
		}
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("sleep interrupted: %w", ctx.Err())
	case <-t.C:
		return nil
	}
}
