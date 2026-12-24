package consumer_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/consumer"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
)

func startPool(t *testing.T, cfg consumer.Config) context.Context {
	t.Helper()
	p, err := consumer.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	runPool(ctx, p)
	return ctx
}

func submit(ctx context.Context, t *testing.T, bus command.Transport, id string) command.Task {
	t.Helper()
	task, err := bus.Submit(ctx, command.SubmitRequest{Queue: "conv", CommandID: command.CommandID(id), Key: command.Key(id)})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

// A handler that honours its context is cancelled at the deadline and the
// attempt is failed with a retryable code, so the message is delivered again
// instead of being processed for ever.
func TestAMessageIsNotProcessedBeyondTheHandlerTimeout(t *testing.T) {
	bus := memory.Open()
	var starts atomic.Int32
	handler := func(ctx context.Context, _ command.Task) error {
		starts.Add(1)
		<-ctx.Done()
		return ctx.Err()
	}
	ctx := startPool(t, consumer.Config{Transport: bus, Queue: "conv", Handler: handler, Concurrency: 1, HandlerTimeout: 100 * time.Millisecond})
	task := submit(ctx, t, bus, "slow")
	waitFor(t, 3*time.Second, func() bool {
		got, err := bus.GetTask(ctx, task.UID)
		return err == nil && got.Code == command.CodeUnavailable && got.Attempt >= 1
	})
	waitFor(t, 5*time.Second, func() bool { return starts.Load() >= 2 }) // retried after its backoff
}

// A handler that ignores its context cannot be stopped, but it does not hold
// the message: the attempt is failed at the deadline.
func TestAHandlerThatIgnoresItsContextDoesNotHoldItsMessage(t *testing.T) {
	bus := memory.Open()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	handler := func(context.Context, command.Task) error { <-release; return nil }
	ctx := startPool(t, consumer.Config{Transport: bus, Queue: "conv", Handler: handler, Concurrency: 1, HandlerTimeout: 100 * time.Millisecond})
	task := submit(ctx, t, bus, "stuck")
	waitFor(t, 3*time.Second, func() bool {
		got, err := bus.GetTask(ctx, task.UID)
		return err == nil && got.Code == command.CodeUnavailable
	})
}

// renewingBus is a bus whose leases a holder must extend.
type renewingBus struct {
	command.Transport
	renewed atomic.Int32
	lost    atomic.Bool
}

func (b *renewingBus) Renew(context.Context, string, string) error {
	b.renewed.Add(1)
	if b.lost.Load() {
		return command.ErrLeaseLost
	}
	return nil
}

// While a handler works, the pool keeps its lease alive; the handler itself
// knows nothing of it.
func TestTheLeaseIsRenewedWhileAHandlerRuns(t *testing.T) {
	bus := &renewingBus{Transport: memory.Open(memory.WithLeaseDuration(600 * time.Millisecond))}
	handler := func(context.Context, command.Task) error { time.Sleep(900 * time.Millisecond); return nil }
	ctx := startPool(t, consumer.Config{Transport: bus, Queue: "conv", Handler: handler, Concurrency: 1, HandlerTimeout: 5 * time.Second})
	submit(ctx, t, bus, "long")
	waitFor(t, 5*time.Second, func() bool { return bus.renewed.Load() >= 2 })
}

// A holder that learns its lease was taken stops working: another consumer may
// hold the message now.
func TestAHandlerIsCancelledWhenItsLeaseIsLost(t *testing.T) {
	bus := &renewingBus{Transport: memory.Open(memory.WithLeaseDuration(600 * time.Millisecond))}
	bus.lost.Store(true)
	cancelled := make(chan struct{})
	handler := func(ctx context.Context, _ command.Task) error { <-ctx.Done(); close(cancelled); return ctx.Err() }
	ctx := startPool(t, consumer.Config{Transport: bus, Queue: "conv", Handler: handler, Concurrency: 1, HandlerTimeout: 10 * time.Second})
	submit(ctx, t, bus, "lost")
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("the handler kept running after it lost its lease")
	}
}
