package trigger

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
)

// startAndCount runs trig until the handler has answered want sends, and checks
// it ends cleanly with its context.
func startAndCount(t *testing.T, calls *atomic.Int32, want int32, start func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- start(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && calls.Load() < want {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("the timer must end cleanly: %v", err)
	}
	if got := calls.Load(); got < want {
		t.Fatalf("the timer sent %d commands, want at least %d", got, want)
	}
}

// The input migration is a leader-only runnable on a timer: every tick sends
// one contract.InputMigration, and the handler's count is logged, never fatal.
func TestInputMigrationSendsItsCommandOnATimer(t *testing.T) {
	var calls atomic.Int32
	p := command.NewProcessor(nil)
	if err := command.Register(p, func(contract.InputMigration) (int, error) { calls.Add(1); return 1, nil }); err != nil {
		t.Fatal(err)
	}
	trig := &InputMigration{Commands: p, Interval: 10 * time.Millisecond}
	startAndCount(t, &calls, 2, trig.Start)
}

func TestOrphanSweepSendsItsCommandOnATimer(t *testing.T) {
	var calls atomic.Int32
	p := command.NewProcessor(nil)
	if err := command.Register(p, func(contract.OrphanSweep) (int, error) { calls.Add(1); return 0, nil }); err != nil {
		t.Fatal(err)
	}
	trig := &OrphanSweep{Commands: p, Interval: 10 * time.Millisecond}
	startAndCount(t, &calls, 2, trig.Start)
}

func TestIntervalDefaultsWhenUnset(t *testing.T) {
	if got := orDefault(0, DefaultOrphanSweepInterval); got != DefaultOrphanSweepInterval {
		t.Fatalf("zero interval must fall back, got %v", got)
	}
	if got := orDefault(time.Second, DefaultOrphanSweepInterval); got != time.Second {
		t.Fatalf("a set interval must win, got %v", got)
	}
}
