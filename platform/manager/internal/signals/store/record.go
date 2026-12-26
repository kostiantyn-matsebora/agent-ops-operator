// Package store is the signals module's own state: the record types of the
// Signals, Cooldowns and Receipts collections, their indexes and
// declarations, and the per-backend layouts that map each onto the kube and
// nats backends (manager-modulith design D6). The foundation keeps the generic
// contract and the generic constructors; this package names the kinds.
package store

import (
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain"
)

// The record types are the module's domain data, defined beside the rules that
// act on them; the store names them for the collections it keeps.
type (
	// SignalClaimant is one claimant's routing workflow for a Signal.
	SignalClaimant = domain.SignalClaimant
	// SignalRecord is the durable message of one admitted signal.
	SignalRecord = domain.SignalRecord
	// Received is a source's receipt counters.
	Received = domain.Received
	// CooldownEntry is one initiationId admitted on a source.
	CooldownEntry = domain.CooldownEntry
	// CooldownWindow is one source's whole cooldown window.
	CooldownWindow = domain.CooldownWindow
)

// SignalArrivesBefore orders two signals by arrival; see domain.
func SignalArrivesBefore(a, b *SignalRecord) bool { return domain.SignalArrivesBefore(a, b) }

// SignalRollupPhase derives a signal's phase from its claimants alone; see
// domain.RollupPhase.
func SignalRollupPhase(claimants []SignalClaimant) string { return domain.RollupPhase(claimants) }

// The signal indexes (design D-2). A terminal record is bounded by rate times
// TTL and never returned by a non-terminal index, so a flapping source does not
// slow the per-source cap. A signal whose phase is absent counts as
// non-terminal.
var (
	// SignalAll lists every visible signal: the consumer's initial pass after
	// a leader change reads it. Value: "".
	SignalAll = state.NewIndex("all", func(*SignalRecord) (string, bool) { return "", true }) //nolint:gochecknoglobals // an index is a package-level value the backends and the conformance suite share by identity
	// SignalNonTerminalBySource lists one source's signals that are not
	// terminal, the set the per-source cap counts. Value: the source.
	SignalNonTerminalBySource = state.NewIndex("nonTerminalBySource", func(r *SignalRecord) (string, bool) { //nolint:gochecknoglobals // shared by identity, see SignalAll
		return r.SourceRef, !r.Terminal()
	})
	// SignalNonTerminalByInitiation lists one conversation's non-terminal
	// signals on one source: the earlier messages a signal must wait for.
	// Value: IndexValue(source, initiationId).
	SignalNonTerminalByInitiation = state.NewIndex("nonTerminalByInitiation", func(r *SignalRecord) (string, bool) { //nolint:gochecknoglobals // shared by identity, see SignalAll
		return state.IndexValue(r.SourceRef, r.InitiationID), !r.Terminal()
	})
	// SignalBySource lists one source's signals in ANY phase, the set the
	// release of a deleted source removes. Value: the source.
	SignalBySource = state.NewIndex("bySource", func(r *SignalRecord) (string, bool) { //nolint:gochecknoglobals // shared by identity, see SignalAll
		return r.SourceRef, true
	})
)

// The declarations of the three collections the module owns: each names the
// kind, its indexes and its expiry, the facts a backend and the conformance
// suite take from here and from nowhere else (foundation design D-1).
var (
	// SignalsDecl declares the Signals collection. A terminal record expires.
	SignalsDecl = state.Decl[SignalRecord]{ //nolint:gochecknoglobals // a declaration is the one fact a backend and the conformance suite share
		Name:    "signals",
		Indexes: []state.Index[SignalRecord]{SignalAll, SignalNonTerminalBySource, SignalNonTerminalByInitiation, SignalBySource},
		Expiry:  func(r *SignalRecord) *time.Time { return r.ExpiresAt },
	}
	// CooldownsDecl declares the Cooldowns collection, one window per source.
	CooldownsDecl = state.Decl[CooldownWindow]{Name: "cooldowns"} //nolint:gochecknoglobals // a declaration, see SignalsDecl
	// ReceiptsDecl declares the Receipts collection, one counter per source.
	ReceiptsDecl = state.Decl[Received]{Name: "receipts"} //nolint:gochecknoglobals // a declaration, see SignalsDecl
)

// Collections are the three collections the module owns, handed to its entry
// whole and to nothing else (design D6): reaching another module's state does
// not compile.
type Collections struct {
	// Signals are the durable messages of admitted signals. Terminal ones
	// expire.
	Signals state.Expiring[SignalRecord]
	// Cooldowns holds one window per signal source, keyed by the source's
	// name. A source with nothing recorded reads not found.
	Cooldowns state.Collection[CooldownWindow]
	// Receipts holds one counter per signal source, keyed by the source's
	// name. A source that counted nothing reads not found.
	Receipts state.Collection[Received]
}
