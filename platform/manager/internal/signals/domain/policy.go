package domain

import (
	"fmt"
	"sort"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain/phase"
)

// The signal kinds a sender may name, the closed vocabulary of
// SignalSpec.Kind. Chat is a person on a chat surface, task a one-off machine
// ask, job a recurring tick, alert the default.
const (
	KindChat  = "chat"
	KindTask  = "task"
	KindJob   = "job"
	KindAlert = "alert"
)

// Drop reasons, mirroring api/v1alpha1.SignalDropReason: why a Signal ended
// Dropped, strictly before any claimant exists.
const (
	DropUnclaimed     = "unclaimed"
	DropAmbiguous     = "ambiguous"
	DropUnaddressable = "unaddressable"
	DropCooldown      = "cooldown"
	DropCapacity      = "capacity"
	DropOverflow      = "overflow"
	DropExhausted     = "exhausted"
)

// ListCommand is the name the chat surface's pipeline listing parses to,
// mirrored from the channels side: the notices below point a reader at it.
const ListCommand = "pipelines"

// The defaults of the signal bounds (chart keys signalTtlRouted,
// signalTtlDropped, signalTtlFailed, signalRetryDeadline, maxSignalsPerSource).
// Zero on Bounds means "use this", never "off": every bound is a safety rail
// on the store or on the leader.
const (
	DefaultTTLRouted     = 8 * time.Hour
	DefaultTTLDropped    = 4 * time.Hour
	DefaultTTLFailed     = 72 * time.Hour // the record an operator investigates
	DefaultRetryDeadline = time.Hour
	DefaultMaxPerSource  = 200
)

// Bounds are the consumer's configurable limits. The zero value of each field
// means its default.
type Bounds struct {
	RetryDeadline time.Duration
	MaxPerSource  int
	TTLRouted     time.Duration
	TTLDropped    time.Duration
	TTLFailed     time.Duration
}

func orDuration(v, def time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return def
}

// Deadline is the retry deadline measured from a signal's first attempt.
func (b Bounds) Deadline() time.Duration { return orDuration(b.RetryDeadline, DefaultRetryDeadline) }

// Cap is the most non-terminal Signals one source may hold.
func (b Bounds) Cap() int {
	if b.MaxPerSource > 0 {
		return b.MaxPerSource
	}
	return DefaultMaxPerSource
}

// TTLFor is the expiry window of a TERMINAL phase, measured from
// status.completedAt. Each phase has its own.
func (b Bounds) TTLFor(ph string) time.Duration {
	switch ph {
	case phase.Dropped:
		return orDuration(b.TTLDropped, DefaultTTLDropped)
	case phase.Failed:
		return orDuration(b.TTLFailed, DefaultTTLFailed)
	default:
		return orDuration(b.TTLRouted, DefaultTTLRouted)
	}
}

// defaultCooldownHours is a machine source's window when its spec sets none.
const defaultCooldownHours = 6

// CooldownHours is the window, in hours, a source suppresses a repeated
// initiationId for. A spec that sets none gets the machine default, except a
// chat source, which defaults the window OFF: id dedup exists so a flapping
// alert opens one investigation, while a person asking the same thing twice
// means it twice, and swallowing the second ask would be a bug wearing
// dedup's clothes.
func CooldownHours(specHours int32, kind string) int {
	if specHours > 0 {
		return int(specHours)
	}
	if kind == KindChat {
		return 0
	}
	return defaultCooldownHours
}

// RecoverCooldown rebuilds a source's cooldown window from what was recorded.
// A disabled window (hours 0) has nothing to recover.
func RecoverCooldown(hours int, recorded []CooldownEntry) *Cooldown {
	if hours == 0 {
		return NewCooldownFrom(0, nil)
	}
	entries := make([]Entry, 0, len(recorded))
	for _, e := range recorded {
		entries = append(entries, Entry(e))
	}
	return NewCooldownFrom(time.Duration(hours)*time.Hour, entries)
}

// CooldownRecord renders a window as the entries to persist.
func CooldownRecord(cd *Cooldown) []CooldownEntry {
	entries := cd.Entries()
	if entries == nil {
		return nil // window disabled — nothing to recover
	}
	out := make([]CooldownEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, CooldownEntry(e))
	}
	return out
}

// Verdict is the outcome of weighing a signal against the claimants that
// serve its source.
type Verdict int

// The verdicts Judge returns.
const (
	// VerdictProceed: at least one claimant, and the signal may fan out.
	VerdictProceed Verdict = iota
	// VerdictUnclaimed: no Ready Pipeline or Coordinator serves the source.
	VerdictUnclaimed
	// VerdictAmbiguous: a bare chat message on a surface several serve.
	VerdictAmbiguous
)

// Judge weighs an UNADDRESSED signal against the number of claimants of its
// source: none is unclaimed, several on a chat surface is ambiguous (the
// message names none of them), anything else proceeds.
func Judge(isChat bool, claimants int) Verdict {
	switch {
	case claimants == 0:
		return VerdictUnclaimed
	case isChat && claimants > 1:
		return VerdictAmbiguous
	default:
		return VerdictProceed
	}
}

// Claimed makes the snapshot entry a record keeps for one claimant, still
// Routing.
func Claimed(kind, name string) SignalClaimant {
	return SignalClaimant{Kind: kind, Name: name, State: phase.ClaimantRouting}
}

// StampAttempt counts a pass and stamps the first one — the origin the retry
// deadline measures from.
func (r *SignalRecord) StampAttempt(now time.Time) {
	r.Attempts++
	if r.FirstAttemptAt == nil {
		at := now.UTC().Truncate(time.Second)
		r.FirstAttemptAt = &at
	}
}

// DropBeforeFanOut ends the signal Dropped with a reason, before any claimant
// exists.
func (r *SignalRecord) DropBeforeFanOut(reason string) {
	r.Phase = phase.Dropped
	r.Reason = reason
}

// FailRouting marks every claimant still Routing Failed and rolls the phase
// up.
func (r *SignalRecord) FailRouting(reason string) {
	for i := range r.Claimants {
		c := &r.Claimants[i]
		if c.State == phase.ClaimantRouting {
			c.State = phase.ClaimantFailed
			c.Reason = reason
		}
	}
	r.Phase = RollupPhase(r.Claimants)
}

// Finish stamps the write that makes a phase terminal: completedAt (never
// moved by a later write), the leader that processed it, and the instant the
// record expires — completedAt plus its phase's TTL, so the same
// compare-and-swap that ends the signal also starts its clock and nothing
// deletes it by hand. Instants are held at the second a stored status keeps,
// so a stamp read back equals the one computed here. A signal not terminal, or
// already stamped, is left alone.
func (r *SignalRecord) Finish(now time.Time, consumer string, b Bounds) {
	if !r.Terminal() || r.CompletedAt != nil {
		return
	}
	at := now.UTC().Truncate(time.Second)
	r.CompletedAt = &at
	r.ConsumedAt = &at
	r.ConsumedBy = consumer
	expires := at.Add(b.TTLFor(r.Phase))
	r.ExpiresAt = &expires
}

// StampExpiry settles the expiry of a terminal signal that carries none: the
// completion time first — taken from the first attempt, then the creation,
// when the record was written without one, never "now", which would restart
// the expiry of a signal that finished days ago — then the instant it removes
// itself. It reports whether it changed the record.
func (r *SignalRecord) StampExpiry(b Bounds) (stamped bool) {
	if r.CompletedAt == nil {
		at := r.CreatedAt
		if r.FirstAttemptAt != nil {
			at = *r.FirstAttemptAt
		}
		r.CompletedAt, stamped = &at, true
	}
	if r.ExpiresAt == nil {
		expires := r.CompletedAt.Add(b.TTLFor(r.Phase))
		r.ExpiresAt, stamped = &expires, true
	}
	return stamped
}

// Exhaust applies the retry deadline: every non-terminal claimant becomes
// Failed with the exhaustion as its reason — or, before fan-out, the Signal is
// Dropped with reason exhausted. It returns the reason it recorded.
func (r *SignalRecord) Exhaust(elapsed time.Duration, b Bounds) string {
	reason := fmt.Sprintf("retry deadline exceeded after %s (limit %s)", elapsed.Round(time.Second), b.Deadline())
	r.terminateFor(DropExhausted, reason)
	return reason
}

// OverflowReason is the claimant reason an over-cap eviction records.
const OverflowReason = "evicted: per-source signal cap exceeded (overflow)"

// Evict terminates the signal to hold the per-source cap: before fan-out it is
// Dropped (reason overflow), after it every non-terminal claimant is Failed
// (reason overflow) and the phase rolls up — Dropped stays strictly
// pre-fan-out.
func (r *SignalRecord) Evict() {
	r.terminateFor(DropOverflow, OverflowReason)
}

func (r *SignalRecord) terminateFor(dropReason, claimantReason string) {
	if len(r.Claimants) == 0 {
		r.DropBeforeFanOut(dropReason)
		return
	}
	r.FailRouting(claimantReason)
}

// Victims picks the OLDEST signals of an over-cap source to evict: live is
// every non-terminal signal of the source including the one in hand, and the
// result is the first len(live)-limit of them by arrival. Nil when the source
// is within its cap.
func Victims(live []*SignalRecord, limit int) []*SignalRecord {
	over := len(live) - limit
	if over <= 0 {
		return nil
	}
	sorted := append([]*SignalRecord(nil), live...)
	sort.Slice(sorted, func(i, j int) bool { return SignalArrivesBefore(sorted[i], sorted[j]) })
	return sorted[:over]
}

// IsHead reports whether sig is the earliest of its (source, initiationId)
// non-terminal signals: an earlier one still in flight goes first, because
// both feed one conversation and appending out of order — or each failing to
// find the conversation the other is creating — is the failure this prevents.
func IsHead(sig *SignalRecord, live []SignalRecord) bool {
	for i := range live {
		if live[i].Name != sig.Name && SignalArrivesBefore(&live[i], sig) {
			return false
		}
	}
	return true
}

// AdapterWorkloadName names the handler-owned workload for a SignalAdapter CR
// (distinct from channel adapters so same-named CRs never collide on workload
// objects). The Service rendered for a ported adapter shares this name.
func AdapterWorkloadName(adapter string) string { return "agentops-signal-" + adapter }
