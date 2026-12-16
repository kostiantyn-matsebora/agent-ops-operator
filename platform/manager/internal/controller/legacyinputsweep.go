package controller

import (
	"context"
	"fmt"
	"time"

	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// DefaultLegacyInputSweepInterval is how often the sweeper looks, and how
// long it waits after starting before the first look. Short, because a
// legacy input only exists transiently during a rolling upgrade (design
// conversation-inputs-on-convoy-queues D11) and blocks nothing today, but
// should drain promptly.
const DefaultLegacyInputSweepInterval = time.Minute

// LegacyInputSweeper moves a conversation's legacy inputs
// (ConversationRecord.Inputs, written before the "in.conversation"
// command-bus queue existed) onto that queue, then clears them from the
// record — release N's own dual-read migration (design
// conversation-inputs-on-convoy-queues D11). Nothing is written back to the
// record's N-1 shape once an input is swept: it lives only on the queue
// from there on.
//
// It runs on a TIMER, not once: during N's rollout an old replica still
// appends to the record, so a later tick catches what an earlier one could
// not yet see. Submitting is idempotent by the input's own id
// (convinput.Submit's commandID is the dedup key), so a resubmit of an
// item already queued is a no-op, not an error.
type LegacyInputSweeper struct {
	Conversations state.Collection[state.ConversationRecord]
	Bus           commandbus.Bus
	// Interval is the period between sweeps; zero means
	// DefaultLegacyInputSweepInterval.
	Interval time.Duration
}

// Start runs until ctx ends. It is a manager Runnable, so it runs only on
// the replica holding the leader Lease — no NeedLeaderElection method,
// the same convention OrphanSweeper uses.
func (s *LegacyInputSweeper) Start(ctx context.Context) error {
	interval := s.Interval
	if interval <= 0 {
		interval = DefaultLegacyInputSweepInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	log := logf.FromContext(ctx).WithName("legacy-input-sweeper")
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if n, err := s.Sweep(ctx); err != nil {
				log.Error(err, "legacy input sweep")
			} else if n > 0 {
				log.Info("migrated legacy conversation inputs onto the queue", "count", n)
			}
		}
	}
}

// Sweep makes one pass over every conversation, PHASE-BLIND — a Closed
// conversation still has a record and can still carry a legacy input, the
// same reasoning housekeeping's own listing uses (invariants.md) — and
// returns how many inputs it migrated in this pass.
func (s *LegacyInputSweeper) Sweep(ctx context.Context) (int, error) {
	log := logf.FromContext(ctx).WithName("legacy-input-sweeper")
	recs, err := s.Conversations.List(ctx, state.ByAll, "")
	if err != nil {
		return 0, fmt.Errorf("legacy input sweep: list conversations: %w", err)
	}
	moved := 0
	for i := range recs {
		rec := &recs[i]
		if len(rec.Inputs) == 0 { //nolint:staticcheck // this sweeper's whole job is reading the legacy record (D11)
			continue
		}
		n, err := s.sweepOne(ctx, rec)
		if err != nil {
			// Logged and skipped, not returned: one conversation's submit
			// failure must never block every other conversation's own
			// sweep this tick, and the next tick retries this one in full.
			log.Error(err, "left for the next tick", "conversation", rec.Name)
			continue
		}
		moved += n
	}
	return moved, nil
}

// sweepOne submits every one of rec's legacy inputs, keyed by its own id —
// Submit's own idempotency (design D9) makes a resubmit of an
// already-queued item a no-op — then clears only the ones it submitted
// from the record. Any submit failing stops this conversation's pass here
// with NOTHING cleared, so a retry resubmits the whole set, including
// items that already reached the queue, which is exactly what the
// idempotency above makes safe.
//
// An item already named in rec.ProcessedInputIDs is skipped outright,
// never submitted: its run already happened and was already delivered —
// resubmitting it would run a completed input a SECOND time, which the
// bus's own commandID dedup cannot catch, since this item never reached
// the bus the first time around. It is also left in the record rather than
// cleared here: pruneProcessed (conversation_controller.go) already owns
// pruning it and releasing its blob, on every reconcile, unaffected by
// this sweep.
func (s *LegacyInputSweeper) sweepOne(ctx context.Context, rec *state.ConversationRecord) (int, error) {
	processed := make(map[string]bool, len(rec.ProcessedInputIDs)) //nolint:staticcheck // this sweeper's whole job is reading the legacy record (D11)
	for _, id := range rec.ProcessedInputIDs {                     //nolint:staticcheck // same
		processed[id] = true
	}
	submitted := make(map[string]bool, len(rec.Inputs)) //nolint:staticcheck // same
	for _, item := range rec.Inputs {                   //nolint:staticcheck // same
		if processed[item.ID] {
			continue
		}
		if _, err := convinput.Submit(ctx, s.Bus, rec.Name, item.ID, item); err != nil {
			return 0, fmt.Errorf("submit legacy input %q of %q: %w", item.ID, rec.Name, err)
		}
		submitted[item.ID] = true
	}
	// state.Mutate re-reads the record, so this filters a FRESH copy: an
	// item a straggling old replica appended between this sweep's own List
	// and its submits above is never in `submitted`, and so survives here
	// for the next tick to pick up — never cleared by this one.
	if _, err := state.Mutate(ctx, s.Conversations, state.Key(rec.Name), func(r *state.ConversationRecord) error {
		kept := r.Inputs[:0]            //nolint:staticcheck // this sweeper's whole job is clearing the legacy record (D11)
		for _, item := range r.Inputs { //nolint:staticcheck // same
			if !submitted[item.ID] {
				kept = append(kept, item)
			}
		}
		r.Inputs = kept //nolint:staticcheck // same
		return nil
	}); err != nil {
		return 0, fmt.Errorf("clear legacy inputs of %q: %w", rec.Name, err)
	}
	return len(submitted), nil
}
