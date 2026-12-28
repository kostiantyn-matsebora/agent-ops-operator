package domain

import (
	"testing"
	"time"
)

func TestAgeSecondsIsZeroForNothingUnparsableAndTheFuture(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cases := map[string]float64{
		"":                          0,
		"garbage":                   0,
		"2026-01-01T12:00:30Z":      0,
		"2026-01-01T11:59:00Z":      60,
		"2026-01-01T11:59:00.5Z":    59.5,
		"2026-01-01T11:00:00+00:00": 3600,
	}
	for stamp, want := range cases {
		if got := AgeSeconds(now, stamp); got != want {
			t.Errorf("AgeSeconds(%q) = %v, want %v", stamp, got, want)
		}
	}
}

func TestAtCeilingNeedsALimit(t *testing.T) {
	if AtCeiling(5, 0) || !AtCeiling(5, 5) || AtCeiling(4, 5) {
		t.Fatal("at the ceiling means a limit is set and in-use has reached it")
	}
}
