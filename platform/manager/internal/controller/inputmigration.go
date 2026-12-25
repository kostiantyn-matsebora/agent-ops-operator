package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// DefaultInputMigrationInterval is how often the sweep looks. It is short
// because the sweep is what makes a legacy input run at all: nothing reads the
// record's own input list any more.
const DefaultInputMigrationInterval = 10 * time.Second

// InputMigrationSweeper moves the inputs a release before the input queue left
// on conversation records onto the queue, then clears them from the record.
// It is the dual read of conversation-inputs-on-convoy-queues design D11, kept
// for one release.
//
// It runs on a timer, never once, because a replica of the earlier release
// still appends to the record while a rollout is under way. It is a manager
// Runnable, so only the replica holding the leader Lease sweeps.
//
// Idempotent by input id: the id is the submit's command id, so a pass that
// died between the submit and the clear queues nothing twice. Inputs a legacy
// run consumed (processed, or named by its still-unreported inflight entry)
// are never queued.
type InputMigrationSweeper struct {
	Conversations state.Collection[state.ConversationRecord]
	Inputs        *inputqueue.Queue
	Blobs         state.Blobs
	// Commands is the shared processor the sweep runs behind its ticker
	// trigger. main plugs it and calls RegisterCommands.
	Commands *command.Processor
	// Interval is the period between sweeps, zero meaning
	// DefaultInputMigrationInterval.
	Interval time.Duration
}

// InputMigrationCommand is one sweep pass. The trigger (the leader-gated
// ticker) sends it, the handler is the pure domain Sweep.
type InputMigrationCommand struct{}

var _ manager.Runnable = (*InputMigrationSweeper)(nil)

// RegisterCommands registers the sweep handler on the shared processor.
func (s *InputMigrationSweeper) RegisterCommands() {
	_ = command.Register(s.Commands, func(InputMigrationCommand) (int, error) {
		return s.Sweep(context.Background())
	})
}

// Start runs until ctx ends.
func (s *InputMigrationSweeper) Start(ctx context.Context) error {
	interval := s.Interval
	if interval <= 0 {
		interval = DefaultInputMigrationInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	log := logf.FromContext(ctx).WithName("input-migration")
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			n, err := command.Send[InputMigrationCommand, int](s.Commands, InputMigrationCommand{})
			if err != nil {
				log.Error(err, "input migration sweep")
			} else if n > 0 {
				log.Info("moved legacy record inputs onto the input queue", "count", n)
			}
		}
	}
}

// Sweep makes one pass and returns how many inputs it queued. A conversation
// that fails does not stop the others: every failure is returned together.
func (s *InputMigrationSweeper) Sweep(ctx context.Context) (int, error) {
	convs, err := s.Conversations.List(ctx, state.ByAll, "")
	if err != nil {
		return 0, fmt.Errorf("list conversations to migrate legacy inputs: %w", err)
	}
	moved := 0
	var failures []error
	for i := range convs {
		n, sweepErr := s.sweepConversation(ctx, &convs[i])
		moved += n
		if sweepErr != nil {
			failures = append(failures, sweepErr)
		}
	}
	return moved, errors.Join(failures...)
}

// sweepConversation queues a record's pending legacy inputs, releases the
// payloads of the processed ones, and clears both from the record. A
// conversation on its way out is left to its finalizer.
func (s *InputMigrationSweeper) sweepConversation(ctx context.Context, rec *state.ConversationRecord) (int, error) {
	if rec.DeletionRequestedAt != nil || !rec.HasLegacyInputs() {
		return 0, nil
	}
	cleared := map[string]bool{}
	moved, err := s.queuePending(ctx, rec, cleared)
	if err != nil {
		return 0, err
	}
	if releaseErr := s.releaseProcessed(ctx, rec, cleared); releaseErr != nil {
		return moved, releaseErr
	}
	if len(cleared) == 0 {
		return moved, nil
	}
	_, err = state.Mutate(ctx, s.Conversations, state.Key(rec.Name), func(c *state.ConversationRecord) error {
		c.DropLegacyInputs(cleared)
		return nil
	})
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return moved, fmt.Errorf("clear the migrated legacy inputs of conversation %q: %w", rec.Name, err)
	}
	return moved, nil
}

// queuePending submits each pending legacy input under its own id and notes it
// in cleared.
func (s *InputMigrationSweeper) queuePending(ctx context.Context, rec *state.ConversationRecord, cleared map[string]bool) (int, error) {
	pending := rec.LegacyPendingInputs()
	for i := range pending {
		in := pending[i]
		if err := s.Inputs.Submit(ctx, rec.Name, in.ID, in, nil); err != nil {
			return 0, fmt.Errorf("migrate legacy input %q of conversation %q: %w", in.ID, rec.Name, err)
		}
		cleared[in.ID] = true
	}
	return len(pending), nil
}

// releaseProcessed deletes the payload of each input an earlier release already
// ran and notes it in cleared.
func (s *InputMigrationSweeper) releaseProcessed(ctx context.Context, rec *state.ConversationRecord, cleared map[string]bool) error {
	processed := rec.LegacyProcessedInputs()
	for i := range processed {
		in := &processed[i]
		if in.PayloadRef != "" {
			if err := s.Blobs.Delete(ctx, in.PayloadRef); err != nil {
				return fmt.Errorf("release the payload of processed legacy input %q of %q: %w", in.ID, rec.Name, err)
			}
		}
		cleared[in.ID] = true
	}
	return nil
}
