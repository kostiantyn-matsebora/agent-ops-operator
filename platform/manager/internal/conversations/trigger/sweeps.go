package trigger

import (
	"context"
	"time"

	logf "sigs.k8s.io/controller-runtime/pkg/log"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
)

// DefaultOrphanSweepInterval is how often the orphan sweep looks, and how long
// it waits after starting before the first look.
const DefaultOrphanSweepInterval = 5 * time.Minute

// DefaultInputMigrationInterval is how often the input migration sweep looks.
// It is short because the sweep is what makes a legacy input run at all:
// nothing reads the record's own input list any more.
const DefaultInputMigrationInterval = 10 * time.Second

// OrphanSweep is the timer of the orphan sweep: every interval it sends one
// contract.OrphanSweep. It is a leader-gated runnable, so only the replica
// holding the Lease sweeps.
type OrphanSweep struct {
	Commands *command.Processor
	// Interval is the period between sweeps; zero means
	// DefaultOrphanSweepInterval.
	Interval time.Duration
}

// Start runs until ctx ends.
func (t *OrphanSweep) Start(ctx context.Context) error {
	log := logf.FromContext(ctx).WithName("orphan-sweeper")
	tick(ctx, orDefault(t.Interval, DefaultOrphanSweepInterval), func() {
		n, err := command.Send[contract.OrphanSweep, int](t.Commands, contract.OrphanSweep{})
		if err != nil {
			log.Error(err, "orphan sweep")
		} else if n > 0 {
			log.Info("deleted orphaned conversation workloads", "count", n)
		}
	})
	return nil
}

// InputMigration is the timer of the input migration sweep.
type InputMigration struct {
	Commands *command.Processor
	// Interval is the period between sweeps; zero means
	// DefaultInputMigrationInterval.
	Interval time.Duration
}

// Start runs until ctx ends.
func (t *InputMigration) Start(ctx context.Context) error {
	log := logf.FromContext(ctx).WithName("input-migration")
	tick(ctx, orDefault(t.Interval, DefaultInputMigrationInterval), func() {
		n, err := command.Send[contract.InputMigration, int](t.Commands, contract.InputMigration{})
		if err != nil {
			log.Error(err, "input migration sweep")
		} else if n > 0 {
			log.Info("moved legacy record inputs onto the input queue", "count", n)
		}
	})
	return nil
}

func orDefault(d, fallback time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return fallback
}

// tick calls fn every interval until ctx ends.
func tick(ctx context.Context, interval time.Duration, fn func()) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			fn()
		}
	}
}
