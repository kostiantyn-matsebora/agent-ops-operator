package handler

import (
	"strings"
	"testing"
)

func TestCorrectiveInputTextNamesTheRuleAndTheRoster(t *testing.T) {
	text := correctiveInputText([]string{"triage", "fixer"})
	for _, want := range []string{"ended without a move", "Every turn ends in invoke, escalate, close", "invoke one of triage, fixer", "escalate to a person", "close with a reason"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %q", want, text)
		}
	}
	if bare := correctiveInputText(nil); !strings.Contains(bare, "invoke one of the roster") {
		t.Fatalf("an unreadable Coordinator leaves the roster unnamed, got %q", bare)
	}
}

func TestSecondMissDigestIsBounded(t *testing.T) {
	long := strings.Repeat("é", 800)
	digest := secondMissDigest([]string{"triage"}, long)
	if !strings.Contains(digest, "two turns in a row") || !strings.Contains(digest, "Roster: triage.") {
		t.Fatalf("the digest must say what happened and who was available, got %q", digest)
	}
	if got := len([]rune(digest)); got > 700 {
		t.Fatalf("the quoted result must be bounded, digest is %d runes", got)
	}
	if !strings.HasSuffix(digest, "…") {
		t.Fatalf("a cut result must read as a fragment, got %q", digest[len(digest)-20:])
	}
	if plain := secondMissDigest(nil, ""); strings.Contains(plain, "last result") || !strings.Contains(plain, "the roster") {
		t.Fatalf("no result quotes nothing, no roster says so, got %q", plain)
	}
}
