// Package storetest is the signals module's own conformance wiring: the one
// Fixture per collection the module owns and the entry points that walk them
// through the foundation's generic suite, so a backend test proves the three
// collections pass exactly as it proves the inventory's own.
package storetest

import (
	"strconv"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/conformance"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain/phase"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"
)

func intMarker(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// Run walks the three collections through the generic suite. open must return
// a fresh, empty, isolated set on every call.
func Run(t *testing.T, open func() store.Collections) {
	t.Helper()
	t.Run("Signals", func(t *testing.T) {
		conformance.RunExpiring(t, func() state.Expiring[store.SignalRecord] { return open().Signals }, store.SignalsDecl, SignalFixture)
	})
	t.Run("Cooldowns", func(t *testing.T) {
		conformance.Run(t, func() state.Collection[store.CooldownWindow] { return open().Cooldowns }, store.CooldownsDecl, CooldownFixture)
	})
	t.Run("Receipts", func(t *testing.T) {
		conformance.Run(t, func() state.Collection[store.Received] { return open().Receipts }, store.ReceiptsDecl, ReceiptFixture)
	})
}

// Bench walks the three collections through the generic benchmark.
func Bench(b *testing.B, open func() store.Collections) {
	b.Helper()
	b.Run("Signals", func(b *testing.B) {
		conformance.Bench(b, func() state.Collection[store.SignalRecord] { return open().Signals }, store.SignalsDecl, SignalFixture)
	})
	b.Run("Cooldowns", func(b *testing.B) {
		conformance.Bench(b, func() state.Collection[store.CooldownWindow] { return open().Cooldowns }, store.CooldownsDecl, CooldownFixture)
	})
	b.Run("Receipts", func(b *testing.B) {
		conformance.Bench(b, func() state.Collection[store.Received] { return open().Receipts }, store.ReceiptsDecl, ReceiptFixture)
	})
}

// SignalFixture drives RunExpiring over Stores.Signals. Edit's marker -1 is
// the one convention expiring.go relies on: a negative marker sets a past
// expiry instead of touching Attempts, since a time.Time has no int
// representation the way every other status field here does. Attempts,
// not Reason, carries the marker: Reason is a closed enum of drop reasons
// (agentops.dev_signals.yaml) and rejects an arbitrary int.
var SignalFixture = conformance.Fixture[store.SignalRecord]{ //nolint:gochecknoglobals // a fixture is read-only data the conformance suite is handed
	New: func() store.SignalRecord {
		return store.SignalRecord{SourceRef: "fixture-source", Adapter: "cron", InitiationID: "fixture-init", Attempts: -1}
	},
	Edit: func(rec store.SignalRecord, marker int) store.SignalRecord {
		if marker < 0 {
			past := time.Now().Add(time.Duration(marker) * time.Hour)
			rec.ExpiresAt = &past
			return rec
		}
		rec.Attempts = int32(marker)
		return rec
	},
	Marker: func(rec store.SignalRecord) int { return int(rec.Attempts) },
	Key:    func(label string) state.Key { return state.Key("sig-" + label) },
	KeyOf:  func(rec store.SignalRecord) state.Key { return state.Key(rec.Name) },

	Indexed: signalIndexPool(),

	Identity: &conformance.IdentityFixture[store.SignalRecord]{
		ID:        func(rec store.SignalRecord) string { return rec.ID },
		CreatedAt: func(rec store.SignalRecord) time.Time { return rec.CreatedAt },
		Forge: func(rec store.SignalRecord) store.SignalRecord {
			rec.ID, rec.CreatedAt = "forged", time.Unix(1, 0)
			return rec
		},
	},
}

// signalIndexPool partitions every one of
// store.SignalsDecl.Indexes: SignalAll (everything),
// SignalNonTerminalBySource and SignalNonTerminalByInitiation (sig-idx-b is
// terminal and excluded from both), SignalBySource (every phase, sig-idx-b
// included).
func signalIndexPool() []conformance.Keyed[store.SignalRecord] {
	rec := func(name, source, init, phase string) store.SignalRecord {
		return store.SignalRecord{Name: name, SourceRef: source, Adapter: "cron", InitiationID: init, Phase: phase}
	}
	return []conformance.Keyed[store.SignalRecord]{
		{Key: "sig-idx-a", Record: rec("sig-idx-a", "idx-source-a", "idx-init-x", "")},
		{Key: "sig-idx-b", Record: rec("sig-idx-b", "idx-source-a", "idx-init-x", phase.Routed)},
		{Key: "sig-idx-c", Record: rec("sig-idx-c", "idx-source-a", "idx-init-y", "")},
		{Key: "sig-idx-d", Record: rec("sig-idx-d", "idx-source-b", "idx-init-x", "")},
	}
}

// CooldownFixture drives Run over the Cooldowns collection. The whole window is
// replaced on every write (design D-3: "a replace writes all of it"), so
// Edit ignores rec entirely and Marker reads the one entry's InitiationID —
// Key always names conformance.FixtureSourceName, the one SignalSource every leaf's
// fresh open() provisions.
var CooldownFixture = conformance.Fixture[store.CooldownWindow]{ //nolint:gochecknoglobals // read-only fixture, see SignalFixture
	New: func() store.CooldownWindow {
		return store.CooldownWindow{Entries: []store.CooldownEntry{{InitiationID: "seed", At: time.Now().UTC().Truncate(time.Second)}}}
	},
	Edit: func(_ store.CooldownWindow, marker int) store.CooldownWindow {
		return store.CooldownWindow{Entries: []store.CooldownEntry{{InitiationID: strconv.Itoa(marker), At: time.Now().UTC().Truncate(time.Second)}}}
	},
	Marker: func(rec store.CooldownWindow) int {
		if len(rec.Entries) == 0 {
			return -999
		}
		return intMarker(rec.Entries[0].InitiationID)
	},
	Key: func(string) state.Key { return state.Key(conformance.FixtureSourceName) },
}

// ReceiptFixture drives Run over the Receipts collection. New's Total is -1, distinct
// from every marker Edit ever writes (0 and up): a write landing is proved
// by the revision moving, and a same-valued write (New's baseline happening
// to equal a scenario's first marker) would patch no actual difference and
// never move it.
var ReceiptFixture = conformance.Fixture[store.Received]{ //nolint:gochecknoglobals // read-only fixture, see SignalFixture
	New: func() store.Received {
		now := time.Now().UTC().Truncate(time.Second)
		return store.Received{Total: -1, Last: &now}
	},
	Edit: func(_ store.Received, marker int) store.Received {
		now := time.Now().UTC().Truncate(time.Second)
		return store.Received{Total: int64(marker), Last: &now}
	},
	Marker: func(rec store.Received) int { return int(rec.Total) },
	Key:    func(string) state.Key { return state.Key(conformance.FixtureSourceName) },
}
