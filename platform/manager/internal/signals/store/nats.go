package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	natsstate "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/nats"
)

// The bucket of each collection, before the backend's own scope prefix: one
// per kind, so per-kind history, limits and replica count stay independent.
const (
	bucketSignals   = "signals"
	bucketCooldowns = "cooldowns"
	bucketReceipts  = "receipts"
)

// SignalsLayout maps the signal record onto the nats backend: ID/CreatedAt are
// its own fields; it carries no finalizer notion (a terminal Signal expires
// instead, design D-6), so Hold stays nil.
func SignalsLayout() natsstate.Layout[SignalRecord] {
	return natsstate.Layout[SignalRecord]{
		Decl: SignalsDecl,
		Identity: &natsstate.IdentityLayout[SignalRecord]{
			Get: func(r *SignalRecord) (string, time.Time) { return r.ID, r.CreatedAt },
			Set: func(r *SignalRecord, id string, at time.Time) { r.ID, r.CreatedAt = id, at },
		},
		SetName: func(r *SignalRecord, name string) { r.Name = name },
	}
}

// CooldownsLayout maps a source's whole cooldown window. It carries neither a
// minted identity nor a finalizer notion: a replace writes all of it, so
// Identity and Hold both stay nil.
func CooldownsLayout() natsstate.Layout[CooldownWindow] {
	return natsstate.Layout[CooldownWindow]{Decl: CooldownsDecl}
}

// ReceiptsLayout maps a source's receipt counters, carrying neither identity
// nor a finalizer notion.
func ReceiptsLayout() natsstate.Layout[Received] {
	return natsstate.Layout[Received]{Decl: ReceiptsDecl}
}

// OpenNats opens the module's three collections over the nats backend. The
// Signals expiry sweep runs with the backend's own Run.
func OpenNats(ctx context.Context, b *natsstate.Backend) (Collections, error) {
	signals, err := natsstate.OpenExpiring(ctx, b, bucketSignals, SignalsLayout())
	if err != nil {
		return Collections{}, fmt.Errorf("open the signals collection: %w", err)
	}
	cooldowns, err := natsstate.OpenCollection(ctx, b, bucketCooldowns, CooldownsLayout())
	if err != nil {
		return Collections{}, fmt.Errorf("open the cooldowns collection: %w", err)
	}
	receipts, err := natsstate.OpenCollection(ctx, b, bucketReceipts, ReceiptsLayout())
	if err != nil {
		return Collections{}, fmt.Errorf("open the receipts collection: %w", err)
	}
	return Collections{Signals: signals, Cooldowns: cooldowns, Receipts: receipts}, nil
}

// ImportKind is the module's share of the one-time import from the kube
// backend: every signal, then each source's cooldown window and receipt
// counters, copied by existence and never over a value the live manager wrote.
func ImportKind(src, dst Collections) natsstate.ImportKind {
	return func(ctx context.Context, im *natsstate.Importer) error {
		if err := importSignals(ctx, im, src, dst); err != nil {
			return fmt.Errorf("import signals: %w", err)
		}
		if err := importCooldownsAndReceipts(ctx, im, src, dst); err != nil {
			return fmt.Errorf("import cooldowns and receipts: %w", err)
		}
		return nil
	}
}

func importSignals(ctx context.Context, im *natsstate.Importer, src, dst Collections) error {
	sigs, err := src.Signals.List(ctx, SignalAll, "")
	if err != nil {
		return err
	}
	for i := range sigs {
		key := state.Key(sigs[i].Name)
		_, sourceRev, getErr := src.Signals.Get(ctx, key)
		if getErr != nil {
			continue
		}
		if cpErr := natsstate.CopyRecord(ctx, im, natsstate.Copy[SignalRecord]{
			Kind: "signals", Key: key, SourceVersion: sourceRev, Record: sigs[i], Dest: dst.Signals,
		}); cpErr != nil {
			return cpErr
		}
	}
	return nil
}

func importCooldownsAndReceipts(ctx context.Context, im *natsstate.Importer, src, dst Collections) error {
	names, err := im.SourceNames.SignalSourceNames(ctx)
	if err != nil {
		return err
	}
	for _, name := range names {
		key := state.Key(name)
		if err := copyIfPresent(ctx, im, natsstate.Copy[CooldownWindow]{Kind: "cooldowns", Key: key, Dest: dst.Cooldowns}, src.Cooldowns); err != nil {
			return err
		}
		if err := copyIfPresent(ctx, im, natsstate.Copy[Received]{Kind: "receipts", Key: key, Dest: dst.Receipts}, src.Receipts); err != nil {
			return err
		}
	}
	return nil
}

// copyIfPresent copies one source's record when it has one — a source that
// recorded nothing has nothing to carry.
func copyIfPresent[T any](ctx context.Context, im *natsstate.Importer, c natsstate.Copy[T], from state.Collection[T]) error {
	rec, rev, err := from.Get(ctx, c.Key)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	c.SourceVersion, c.Record = rev, rec
	return natsstate.CopyRecord(ctx, im, c)
}
