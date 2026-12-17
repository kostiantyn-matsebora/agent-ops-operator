package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// report tells the manager what happened to a run. Delivery that cannot
// succeed is logged and ends here: the loop resumes claiming, and an
// undelivered report's lease lapses so the input is delivered again.
func (c *Consumer) report(ctx context.Context, u Unit, out outcome) error {
	switch out.kind {
	case outcomeDone:
		return c.deliver(ctx, "work/done", func() error { return c.mgr.Done(ctx, u, out.report) })
	case outcomeFail:
		return c.deliver(ctx, "work/failed", func() error { return c.mgr.Failed(ctx, u, out.reason, out.detail) })
	case outcomeAbandon:
		return nil
	}
	return fmt.Errorf("unhandled outcome %d", out.kind)
}

// deliver sends one report with a bounded retry. An outage, a timeout, a 408,
// a 429 or a 5xx is retried; any other 4xx is the manager's verdict on the
// report, and resending the same bytes cannot change it. Every report that is
// not delivered leaves a log line with the status and body.
func (c *Consumer) deliver(ctx context.Context, what string, send func() error) error {
	var last error
	for i := 0; i < c.set.ReportTries; i++ {
		last = send()
		switch {
		case last == nil:
			return nil
		case ctx.Err() != nil:
			return fmt.Errorf("stopping: %w", ctx.Err())
		case isDefinitive(last):
			c.log.Printf("%s refused permanently: %s — not retrying, resuming claims", what, sanitize(last.Error()))
			return nil
		}
		if err := c.clk.Sleep(ctx, c.set.ReportDelay); err != nil {
			return fmt.Errorf("stopping: %w", err)
		}
	}
	c.log.Printf("%s undelivered after %d attempts: %s — resuming claims", what, c.set.ReportTries, sanitize(last.Error()))
	return nil
}

// isDefinitive is true for an answer no retry can change.
func isDefinitive(err error) bool {
	if errors.Is(err, ErrBadReport) {
		return true
	}
	var se *StatusError
	if !errors.As(err, &se) {
		return false
	}
	if se.Status < http.StatusBadRequest || se.Status >= http.StatusInternalServerError {
		return false
	}
	return se.Status != http.StatusRequestTimeout && se.Status != http.StatusTooManyRequests
}
