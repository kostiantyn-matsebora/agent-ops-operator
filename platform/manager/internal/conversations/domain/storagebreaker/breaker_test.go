package storagebreaker

import (
	"testing"
	"time"
)

// The distinction this encodes: ONE conversation reporting that its context
// could not be reached is a loss; EVERY conversation reporting one at the same
// moment is an outage. Collapsing them would turn a recoverable storage incident
// into the permanent, irreversible destruction of every active conversation's
// context — worse than the silent degradation it replaces.

func breakerAt(t *testing.T, base time.Time) (*Breaker, func(time.Duration)) {
	t.Helper()
	now := base
	b := NewWithClock(func() time.Time { return now })
	return b, func(d time.Duration) { now = now.Add(d) }
}

func TestAnIsolatedReportIsALossNotAnOutage(t *testing.T) {
	b, _ := breakerAt(t, time.Now())

	if b.Report() {
		t.Fatal("one conversation losing its context is not evidence about the infrastructure")
	}
	if open, _ := b.Open(); open {
		t.Fatal("breaker must stay closed")
	}
}

func TestEnoughReportsInTheWindowMeanOutage(t *testing.T) {
	b, advance := breakerAt(t, time.Now())

	for i := 1; i < Threshold; i++ {
		if b.Report() {
			t.Fatalf("opened early at report %d", i)
		}
		advance(time.Second)
	}
	if !b.Report() {
		t.Fatal("reports past the threshold within the window must open the breaker")
	}
	open, since := b.Open()
	if !open || since.IsZero() {
		t.Fatalf("open=%v since=%v", open, since)
	}
}

// Losses spread over an afternoon are not an outage — otherwise unrelated
// conversations would eventually hold each other's work hostage.
func TestReportsOutsideTheWindowDoNotAccumulate(t *testing.T) {
	b, advance := breakerAt(t, time.Now())

	for i := 0; i < Threshold*2; i++ {
		if b.Report() {
			t.Fatalf("stale reports accumulated into a false outage at %d", i)
		}
		advance(Window + time.Second)
	}
}

// The breaker closes on a PROBE that succeeded, not on a timer: what matters is
// that contexts are reachable again, and a successful continuation proves it.
func TestASuccessfulContinuationClosesTheBreaker(t *testing.T) {
	b, advance := breakerAt(t, time.Now())
	for i := 0; i < Threshold; i++ {
		b.Report()
		advance(time.Second)
	}
	if open, _ := b.Open(); !open {
		t.Fatal("precondition: breaker should be open")
	}

	b.Continued()

	if open, _ := b.Open(); open {
		t.Fatal("a successful continuation means contexts are reachable — release the held work")
	}
	// ...and the history is cleared, so the next isolated loss is judged on its
	// own rather than on reports from before the outage was resolved.
	if b.Report() {
		t.Fatal("one report after recovery must not re-open immediately")
	}
}

// The provisioning edge has no run to wait on, so its own canary pod reaching
// Running must be enough on its own: ConfirmProbe closes the breaker without
// any continuity report ever arriving.
func TestAConfirmedProbeClosesTheBreakerWithNoContinuityReport(t *testing.T) {
	b, advance := breakerAt(t, time.Now())
	for i := 0; i < Threshold; i++ {
		b.Report()
		advance(time.Second)
	}
	if open, _ := b.Open(); !open {
		t.Fatal("precondition: breaker should be open")
	}

	now := time.Now()
	if !b.ProbeDue(now) {
		t.Fatal("the first attempt after opening should be let through")
	}
	b.Probing("canary-1")

	if !b.ConfirmProbe("canary-1") {
		t.Fatal("the named canary's own pod starting must close the breaker")
	}
	if open, _ := b.Open(); open {
		t.Fatal("a confirmed canary start means storage is reachable again")
	}
}

// An unrelated pod — anything other than the one name ProbeDue let through —
// proves nothing about THIS incident. Confirming it must never close a
// breaker that opened for a real outage, or every open incident would be
// closed by the next unrelated pod anyone happens to reconcile.
func TestConfirmProbeIgnoresAnyOtherName(t *testing.T) {
	b, advance := breakerAt(t, time.Now())
	for i := 0; i < Threshold; i++ {
		b.Report()
		advance(time.Second)
	}
	b.ProbeDue(time.Now())
	b.Probing("canary-1")

	if b.ConfirmProbe("some-other-conversation") {
		t.Fatal("confirming the wrong name must not close the breaker")
	}
	if open, _ := b.Open(); !open {
		t.Fatal("the breaker must stay open for the incident it was tracking")
	}

	if !b.ConfirmProbe("canary-1") {
		t.Fatal("the actual canary must still be able to close it afterward")
	}
}

// Continued (the reporting edge) must clear any in-flight probe too, or a
// stale name from a resolved incident could wrongly confirm a LATER,
// unrelated one.
func TestContinuedClearsAnInFlightProbe(t *testing.T) {
	b, advance := breakerAt(t, time.Now())
	for i := 0; i < Threshold; i++ {
		b.Report()
		advance(time.Second)
	}
	b.ProbeDue(time.Now())
	b.Probing("canary-1")

	b.Continued()

	for i := 0; i < Threshold; i++ {
		b.Report()
		advance(time.Second)
	}
	if open, _ := b.Open(); !open {
		t.Fatal("precondition: a new incident should be open")
	}
	if b.ConfirmProbe("canary-1") {
		t.Fatal("a name probed for a resolved incident must not confirm a new one")
	}
}
