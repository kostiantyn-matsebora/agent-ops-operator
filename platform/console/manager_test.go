package main

import (
	"strings"
	"testing"
)

// A SIGNAL CARD IS FOUR THINGS, NOT ONE PARAGRAPH.
//
// It used to join title, attribution, labels and the payload with single
// newlines and no fence. Markdown reflows that into one running line with a raw
// JSON document embedded mid-sentence — which is what an operator actually saw.
func TestSignalCardIsStructured(t *testing.T) {
	m := &OpMessage{
		Kind: "signal", Title: "Unhealthy: share-manager", Source: "cluster-events",
		Pipeline: "k8s-ops",
		Labels: map[string]string{
			"namespace": "longhorn-system", "severity": "Warning",
			"alertname": "Unhealthy",      // already the title
			"source":    "cluster-events", // already the source line
		},
		Body:     "{\n  \"reason\": \"Unhealthy\"\n}",
		InputRef: "conv-in-1",
	}
	got := m.Render()

	// WHERE IT CAME FROM is labelled and on its own line. It is the first thing
	// asked of an alert, and it used to be a scrap of italic text swallowed by
	// the chip run after it.
	if !strings.Contains(got, "**Source** `cluster-events`") {
		t.Errorf("the signal source is not stated plainly:\n%s", got)
	}
	if !strings.Contains(got, "**Pipeline** `k8s-ops`") {
		t.Errorf("the route is not stated plainly:\n%s", got)
	}

	// The title is plain markdown now — the emoji prefix is a UI-drawn entity
	// icon, not text the manager composes (entity-icons).
	if strings.Contains(got, "📣") {
		t.Errorf("the title must not carry a hard-coded emoji prefix:\n%s", got)
	}

	// LABELS ARE A TABLE, one row each — not a run of k=v on one line.
	if !strings.Contains(got, "| label | value |") {
		t.Errorf("labels are not a table:\n%s", got)
	}
	if !strings.Contains(got, "| `namespace` | longhorn-system |") {
		t.Errorf("label row missing:\n%s", got)
	}

	// LABELS THE CARD ALREADY STATED ARE DROPPED. Suppressed by value, so an
	// adapter with different label NAMES gets the same treatment.
	if strings.Contains(got, "| `alertname` |") {
		t.Error("alertname repeats the title and must be dropped")
	}
	if strings.Contains(got, "| `source` |") {
		t.Error("source repeats the source line and must be dropped")
	}

	// THE PAYLOAD IS NOT IN THE CARD. It travels apart so the browser can put
	// it behind a disclosure control, the way Telegram folds it into an
	// expandable quote.
	if strings.Contains(got, "reason") {
		t.Errorf("the payload is still inline in the card:\n%s", got)
	}
	if p := m.SignalPayload(); !strings.Contains(p, "\"reason\": \"Unhealthy\"") {
		t.Errorf("the payload did not travel separately: %q", p)
	}
	// Blank lines are what make these separate blocks rather than one sentence.
	if n := strings.Count(got, "\n\n"); n < 3 {
		t.Errorf("card has %d block breaks, want the parts separated:\n%s", n, got)
	}
}

// Only a SIGNAL has a payload to fold. An answer is prose to read.
func TestOnlySignalsCarryAPayload(t *testing.T) {
	for _, kind := range []string{"answer", "relay", "notice"} {
		m := &OpMessage{Kind: kind, Body: "some text"}
		if p := m.SignalPayload(); p != "" {
			t.Errorf("%s offered a payload to fold: %q", kind, p)
		}
	}
}

// A payload carrying its own fence must not close ours early.
func TestFenceNests(t *testing.T) {
	got := fence("see ```go\nx := 1\n```")
	if !strings.HasPrefix(got, "````") {
		t.Fatalf("fence did not lengthen to contain the payload:\n%s", got)
	}
}

// A ONE-LINE PAYLOAD IS NOT A DOCUMENT.
//
// A posted task is a sentence somebody wrote. Fenced, it renders as prose in a
// monospaced box that scrolls sideways — the machine-document treatment applied
// to something that is not one.
func TestOneLineProseIsNotFenced(t *testing.T) {
	if got := fence("Report on the longhorn-system namespace, please."); strings.Contains(got, "```") {
		t.Fatalf("a one-line prose payload was fenced: %q", got)
	}
	// A multi-line one still is: it has a shape worth preserving.
	if got := fence("line one\nline two"); !strings.Contains(got, "```") {
		t.Fatalf("a multi-line payload lost its fence: %q", got)
	}
}

// THE MANAGER'S OWN HAND IS NOT A SIGNALSOURCE (coordinator-move-per-turn).
//
// A manager-origin input's Source carries the RULE that produced it, so the
// card that prints "**Source** `move-per-turn`" names a SignalSource nobody
// declared. The card says who wrote it, names the rule as the detail, and
// keeps the manager's text inline — it is the hand-back a person watching is
// meant to read, not an event document to fold.
func TestManagerOriginSignalCardIsAttributedToTheManager(t *testing.T) {
	m := &OpMessage{
		Kind: "signal", OriginKind: "manager", Source: "move-per-turn", Pipeline: "triage",
		Title: "No move this turn",
		Body:  "You ended a turn without invoking, escalating or closing. Roster: `k8s`, `ha`.",
	}
	got := m.Render()

	if !strings.Contains(got, "**From** `manager`") {
		t.Errorf("the card does not say the manager wrote it:\n%s", got)
	}
	if !strings.Contains(got, "**Rule** `move-per-turn`") {
		t.Errorf("the rule is not the card's detail:\n%s", got)
	}
	if strings.Contains(got, "**Source**") {
		t.Errorf("the rule is printed as if it were a SignalSource:\n%s", got)
	}
	if !strings.Contains(got, "**Pipeline** `triage`") {
		t.Errorf("the route is dropped from a manager card:\n%s", got)
	}
	if !strings.Contains(got, "Roster: `k8s`, `ha`.") {
		t.Errorf("the manager's text is not inline on the card:\n%s", got)
	}
	if p := m.SignalPayload(); p != "" {
		t.Errorf("the manager's text must not ALSO travel as a foldable payload: %q", p)
	}
}

// Every other origin kind renders exactly as before — the manager case is one
// more arm, not a rewrite of the card.
func TestSignalOriginCardStillNamesItsSource(t *testing.T) {
	m := &OpMessage{Kind: "signal", OriginKind: "signal", Source: "cluster-events", Body: "{}"}
	got := m.Render()
	if !strings.Contains(got, "**Source** `cluster-events`") || strings.Contains(got, "**From**") {
		t.Errorf("a signal-origin card changed shape:\n%s", got)
	}
	if m.SignalPayload() != "{}" {
		t.Errorf("a signal's payload must still travel apart: %q", m.SignalPayload())
	}
}
