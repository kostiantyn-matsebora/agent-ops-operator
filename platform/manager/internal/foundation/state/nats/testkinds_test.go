package nats

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// The kinds the signals module owns left this package's inventory, but the
// backend's own machinery — the mirror, the expiry sweep, the bootstrap, the
// import's copy rule — is still proved here against kinds of the same shape.
// These are test-local stand-ins opened through the same per-kind openers a
// module uses (OpenCollection, OpenExpiring); the module's own kinds pass the
// same conformance suite from internal/signals/store.

const (
	bucketSignals   = "signals"
	bucketCooldowns = "cooldowns"
	bucketReceipts  = "receipts"
)

type testSignalRecord struct {
	Name         string
	ID           string
	CreatedAt    time.Time
	SourceRef    string
	Adapter      string
	InitiationID string
	Phase        string
	ExpiresAt    *time.Time
}

type testCooldownEntry struct {
	InitiationID string
	At           time.Time
}

type testCooldownWindow struct{ Entries []testCooldownEntry }

type testReceived struct {
	Total int64
	Last  *time.Time
}

var testSignalAll = state.NewIndex("all", func(*testSignalRecord) (string, bool) { return "", true })

var (
	testSignalsDecl = state.Decl[testSignalRecord]{
		Name:    "signals",
		Indexes: []state.Index[testSignalRecord]{testSignalAll},
		Expiry:  func(r *testSignalRecord) *time.Time { return r.ExpiresAt },
	}
	testCooldownsDecl = state.Decl[testCooldownWindow]{Name: "cooldowns"}
	testReceiptsDecl  = state.Decl[testReceived]{Name: "receipts"}
)

func testSignalsLayout() Layout[testSignalRecord] {
	return Layout[testSignalRecord]{
		Decl: testSignalsDecl,
		Identity: &IdentityLayout[testSignalRecord]{
			Get: func(r *testSignalRecord) (string, time.Time) { return r.ID, r.CreatedAt },
			Set: func(r *testSignalRecord, id string, at time.Time) { r.ID, r.CreatedAt = id, at },
		},
		SetName: func(r *testSignalRecord, name string) { r.Name = name },
	}
}

// testKinds are the three stand-in collections opened beside a Backend.
type testKinds struct {
	Signals   state.Expiring[testSignalRecord]
	Cooldowns state.Collection[testCooldownWindow]
	Receipts  state.Collection[testReceived]

	signalsColl   *collection[testSignalRecord]
	cooldownsColl *collection[testCooldownWindow]
	receiptsColl  *collection[testReceived]
}

var (
	kindsMu sync.Mutex
	kindsBy = map[*Backend]*testKinds{}
)

// kindsOf opens (once) the stand-in kinds on b.
func kindsOf(b *Backend) *testKinds {
	kindsMu.Lock()
	defer kindsMu.Unlock()
	if k, ok := kindsBy[b]; ok {
		return k
	}
	ctx := context.Background()
	k := &testKinds{}
	sigs, err := openKind(ctx, b, bucketSignals, testSignalsLayout())
	if err != nil {
		panic(err)
	}
	k.signalsColl = sigs
	exp, err := newExpiring(sigs, b.cfg.sweepInterval)
	if err != nil {
		panic(err)
	}
	b.sweeps = append(b.sweeps, exp)
	k.Signals = exp
	if k.cooldownsColl, err = openKind(ctx, b, bucketCooldowns, Layout[testCooldownWindow]{Decl: testCooldownsDecl}); err != nil {
		panic(err)
	}
	k.Cooldowns = k.cooldownsColl
	if k.receiptsColl, err = openKind(ctx, b, bucketReceipts, Layout[testReceived]{Decl: testReceiptsDecl}); err != nil {
		panic(err)
	}
	k.Receipts = k.receiptsColl
	kindsBy[b] = k
	return k
}

// testImportKind is the share of the one-time import a module owns, over the
// stand-in kinds: the same shape as internal/signals/store's ImportKind.
func testImportKind(src, dst *testKinds) ImportKind {
	return func(ctx context.Context, im *Importer) error {
		if err := testImportSignals(ctx, im, src, dst); err != nil {
			return fmt.Errorf("import signals: %w", err)
		}
		if err := testImportCooldownsAndReceipts(ctx, im, src, dst); err != nil {
			return fmt.Errorf("import cooldowns and receipts: %w", err)
		}
		return nil
	}
}

func testImportSignals(ctx context.Context, im *Importer, src, dst *testKinds) error {
	sigs, err := src.Signals.List(ctx, testSignalAll, "")
	if err != nil {
		return err
	}
	for i := range sigs {
		key := state.Key(sigs[i].Name)
		_, sourceRev, getErr := src.Signals.Get(ctx, key)
		if getErr != nil {
			continue
		}
		if cpErr := CopyRecord(ctx, im, Copy[testSignalRecord]{
			Kind: "signals", Key: key, SourceVersion: sourceRev, Record: sigs[i], Dest: dst.Signals,
		}); cpErr != nil {
			return cpErr
		}
	}
	return nil
}

func testImportCooldownsAndReceipts(ctx context.Context, im *Importer, src, dst *testKinds) error {
	names, err := im.SourceNames.SignalSourceNames(ctx)
	if err != nil {
		return err
	}
	for _, name := range names {
		key := state.Key(name)
		if err := testCopyIfPresent(ctx, im, Copy[testCooldownWindow]{Kind: "cooldowns", Key: key, Dest: dst.Cooldowns}, src.Cooldowns); err != nil {
			return err
		}
		if err := testCopyIfPresent(ctx, im, Copy[testReceived]{Kind: "receipts", Key: key, Dest: dst.Receipts}, src.Receipts); err != nil {
			return err
		}
	}
	return nil
}

func testCopyIfPresent[T any](ctx context.Context, im *Importer, c Copy[T], from state.Collection[T]) error {
	rec, rev, err := from.Get(ctx, c.Key)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	c.SourceVersion, c.Record = rev, rec
	return CopyRecord(ctx, im, c)
}
