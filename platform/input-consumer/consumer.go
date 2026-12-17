package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"
)

// manager is the consumer's view of the manager's work endpoints.
type manager interface {
	Claim(ctx context.Context) (Unit, bool, error)
	Renew(ctx context.Context, u Unit) (int, error)
	Done(ctx context.Context, u Unit, report json.RawMessage) error
	Failed(ctx context.Context, u Unit, reason FailReason, detail string) error
}

// harness is the consumer's view of the runtime container's run API.
type harness interface {
	Ready(ctx context.Context) error
	Start(ctx context.Context, u Unit) (time.Duration, error)
	Status(ctx context.Context, runID string) (RunStatus, error)
	Cancel(ctx context.Context, runID string) error
	Shutdown(ctx context.Context) error
}

// settings are the timings the consumer works to. Production values come from
// the environment (config.go); a test passes small ones.
type settings struct {
	RunTimeout   time.Duration // each run's limit, RUN_TIMEOUT_MS
	IdleTTL      time.Duration // no claim for this long ends the pod
	CancelWait   time.Duration // how long a cancelled run may take to stop
	CancelPoll   time.Duration // status poll while waiting for a cancel
	ReadyPoll    time.Duration // readiness poll before the first claim
	ClaimBackoff time.Duration // pause after a claim the manager failed
	ReportDelay  time.Duration // pause between report delivery attempts
	ReportTries  int           // delivery attempts for one report
}

// ErrCancelIgnored means a cancelled run was still running when its wait ran
// out. Nothing is reported: the process exits and the pod-gone path releases
// the claim, which is the only way to stop a harness that will not.
var ErrCancelIgnored = errors.New("cancelled run did not stop")

// Consumer is the queue consumer for the pod's one conversation. It holds no
// state between inputs beyond the idle deadline.
type Consumer struct {
	mgr manager
	hx  harness
	clk clock
	set settings
	log *log.Logger
}

// Run serves the conversation until it has been idle for the idle limit (nil),
// the context ends, or something only a restart can repair (an error).
func (c *Consumer) Run(ctx context.Context) error {
	if err := c.waitReady(ctx); err != nil {
		return err
	}
	for {
		unit, got, err := c.nextUnit(ctx)
		if err != nil {
			return err
		}
		if !got {
			return c.shutdownHarness(ctx)
		}
		if err := c.handle(ctx, unit); err != nil {
			return err
		}
	}
}

func (c *Consumer) waitReady(ctx context.Context) error {
	for {
		err := c.hx.Ready(ctx)
		if err == nil {
			return nil
		}
		c.log.Printf("harness not ready: %v", err)
		if err := c.clk.Sleep(ctx, c.set.ReadyPoll); err != nil {
			return err
		}
	}
}

// pull is the outcome of one claim attempt, carried back from its goroutine.
type pull struct {
	unit Unit
	got  bool
	err  error
}

// nextUnit claims the next input, or reports false once the idle limit passes
// with no claim held. It abandons its pending pull BEFORE it gives up, then
// still reads the pull's answer: an input the manager delivered in the same
// instant is held and must be run, never dropped by an exit.
func (c *Consumer) nextUnit(ctx context.Context) (Unit, bool, error) {
	deadline := c.clk.Now().Add(c.set.IdleTTL)
	for {
		remaining := deadline.Sub(c.clk.Now())
		if remaining <= 0 {
			return Unit{}, false, nil
		}
		p, idled := c.pullOnce(ctx, c.clk.After(remaining))
		switch {
		case p.err == nil && p.got:
			return p.unit, true, nil
		case errors.Is(p.err, ErrRefused) || ctx.Err() != nil:
			return Unit{}, false, c.fatal(ctx, p.err)
		case idled:
			return Unit{}, false, nil
		case p.err != nil:
			c.log.Printf("claim failed: %v", p.err)
			if err := c.clk.Sleep(ctx, c.set.ClaimBackoff); err != nil {
				return Unit{}, false, err
			}
		}
	}
}

// fatal returns the error that ends the loop: the context's own when the
// process is stopping, else the claim's.
func (c *Consumer) fatal(ctx context.Context, claimErr error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("stopping: %w", err)
	}
	return claimErr
}

// pullOnce runs one claim in its own goroutine so the idle deadline can race
// it. idled is true when the deadline won and the pull was abandoned.
func (c *Consumer) pullOnce(ctx context.Context, idle <-chan time.Time) (p pull, idled bool) {
	pullCtx, abandon := context.WithCancel(ctx)
	defer abandon()
	results := make(chan pull, 1)
	go func() {
		u, got, err := c.mgr.Claim(pullCtx)
		results <- pull{unit: u, got: got, err: err}
	}()
	select {
	case p = <-results:
		return p, false
	case <-idle:
		abandon()
		return <-results, true
	case <-ctx.Done():
		abandon()
		return <-results, false
	}
}

// shutdownHarness ends the runtime container before this process exits. A
// harness that drops the connection as it exits has done what was asked.
func (c *Consumer) shutdownHarness(ctx context.Context) error {
	c.log.Printf("idle for %s with no claim: shutting the harness down", c.set.IdleTTL)
	err := c.hx.Shutdown(ctx)
	var refused *StatusError
	if err != nil && errors.As(err, &refused) {
		return fmt.Errorf("shut the harness down: %w", err)
	}
	if err != nil {
		c.log.Printf("harness shutdown ended without an answer: %v", err)
	}
	return nil
}
