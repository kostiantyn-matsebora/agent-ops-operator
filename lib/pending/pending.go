// Package pending holds the dwell-queue arithmetic signal adapters share: a
// matched record or event waits out its rule's `for` window, and the
// verification that happens at the window's close is judged here.
//
// Only the generic mechanics live here — the verdict vocabulary, how breadth
// (escalation) shortens a wait, the closing part of a window, the recurrence
// test and the refractory period. What an entry accumulates, how a member's
// health is read and what the emitted signal says stay in each adapter.
package pending

import "time"

// Verdict is the outcome of re-checking a condition at the end of its window.
type Verdict int

const (
	// Gone: the condition's subject no longer exists.
	Gone Verdict = iota
	// Healthy: the subject exists and is fine.
	Healthy
	// Unhealthy: the subject is still broken.
	Unhealthy
	// Unknown: no predicate says whether it is broken — rung 2 decides, on
	// recurrence alone.
	Unknown
	// Unreadable: the adapter's own view is unreadable, so the close was not
	// observed — rung 3: emit, failing open.
	Unreadable
)

const (
	// MinRefractory floors the quiet period after an entry emits. Without a
	// floor, a rule with a short dwell would re-report a persistent problem at
	// the tick rate.
	MinRefractory = time.Minute

	// MinEscalationDwell floors how quickly breadth may report. Escalation
	// SHORTENS the dwell; it does not remove it.
	MinEscalationDwell = time.Minute

	// EscalationDivisor sets how much breadth shortens the wait — a quarter,
	// so a 10m rule reports a real outage in 2m30s and still outlasts a
	// restart or rollout.
	EscalationDivisor = 4

	// ClosingWindowDivisor and MinClosingWindow define the CLOSING part of a
	// dwell — the tail a record must still be arriving in for the re-check to
	// believe it: a third of the window actually waited, floored at thirty
	// seconds.
	ClosingWindowDivisor = 3
	MinClosingWindow     = 30 * time.Second
)

// ClosingWindow is how long before the close the closing part of a window
// began, given how long the entry has waited.
func ClosingWindow(waited time.Duration) time.Duration {
	w := waited / ClosingWindowDivisor
	if w < MinClosingWindow {
		w = MinClosingWindow
	}
	return w
}

// ClosingSince is the instant the closing part of an entry's window began.
func ClosingSince(firstSeen, now time.Time) time.Time {
	return now.Add(-ClosingWindow(now.Sub(firstSeen)))
}

// ArrivedInClosing reports whether the latest arrival fell inside the closing
// part of the window.
func ArrivedInClosing(firstSeen, lastSeen, now time.Time) bool {
	return !lastSeen.Before(ClosingSince(firstSeen, now))
}

// StillRecurring is rung 2: was the condition still arriving as the window
// closed? An entry that never saw a second arrival has not recurred at all.
func StillRecurring(firstSeen, lastSeen, now time.Time) bool {
	if lastSeen.Equal(firstSeen) {
		return false
	}
	return ArrivedInClosing(firstSeen, lastSeen, now)
}

// DueAt is when an entry may be decided. With fewer than escalate members it
// is the deadline. At or past it, breadth shortens the wait to a quarter of
// the dwell, floored at MinEscalationDwell and never longer than the dwell
// itself — and never later than the deadline.
func DueAt(firstSeen, deadline time.Time, dwell time.Duration, members, escalate int) time.Time {
	if members < escalate {
		return deadline
	}
	esc := dwell / EscalationDivisor
	if esc < MinEscalationDwell {
		esc = MinEscalationDwell
	}
	if esc > dwell {
		esc = dwell // never delay a rule that is already stricter
	}
	if d := firstSeen.Add(esc); d.Before(deadline) {
		return d
	}
	return deadline
}

// Quiet is the refractory period after a key emits: the rule's dwell, floored
// at MinRefractory.
func Quiet(dwell time.Duration) time.Duration {
	if dwell < MinRefractory {
		return MinRefractory
	}
	return dwell
}

// Refractory remembers when each key last emitted, so a persistent problem is
// not re-reported every tick. It is not safe for concurrent use; the queue
// that owns it holds its own lock.
type Refractory map[string]time.Time

// retention is how long an emission is remembered before Mark prunes it.
const retention = time.Hour

// Suppressed reports whether key emitted recently enough that nothing is to be
// gained by reporting again. An expired record is deleted.
func (r Refractory) Suppressed(key string, now time.Time, dwell time.Duration) bool {
	last, ok := r[key]
	if !ok {
		return false
	}
	if now.Sub(last) < Quiet(dwell) {
		return true
	}
	delete(r, key)
	return false
}

// Mark starts key's refractory window and prunes records older than an hour.
func (r Refractory) Mark(key string, now time.Time) {
	r[key] = now
	for k, t := range r {
		if now.Sub(t) > retention {
			delete(r, k)
		}
	}
}
