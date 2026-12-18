package entrylog

import (
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
)

// TestBackoffNeverUndercutsMin asserts the one property Backoff's doc
// comment promises: jitter narrows the window, it never opens it below Min.
func TestBackoffNeverUndercutsMin(t *testing.T) {
	b := commandbus.Backoff{Min: time.Second, Max: 30 * time.Second, Jitter: true}
	for attempt := 1; attempt <= 10; attempt++ {
		for i := 0; i < 200; i++ {
			if d := Backoff(b, attempt); d < b.Min {
				t.Fatalf("attempt %d: Backoff = %s, want at least Min (%s)", attempt, d, b.Min)
			}
		}
	}
}

func TestBackoffGrowsAndCapsAtMax(t *testing.T) {
	b := commandbus.Backoff{Min: time.Second, Max: 4 * time.Second}
	cases := []struct {
		attempt int
		want    time.Duration
	}{
		{attempt: 0, want: time.Second}, // clamped to 1, same as attempt 1
		{attempt: 1, want: time.Second}, // Min
		{attempt: 2, want: 2 * time.Second},
		{attempt: 3, want: 4 * time.Second}, // capped at Max
		{attempt: 4, want: 4 * time.Second}, // still capped
	}
	for _, c := range cases {
		if got := Backoff(b, c.attempt); got != c.want {
			t.Errorf("attempt %d: Backoff = %s, want %s", c.attempt, got, c.want)
		}
	}
}

func TestBackoffWithNoJitterIsDeterministic(t *testing.T) {
	b := commandbus.Backoff{Min: time.Second, Max: 30 * time.Second}
	for i := 0; i < 20; i++ {
		if d := Backoff(b, 1); d != b.Min {
			t.Fatalf("attempt 1, no jitter: Backoff = %s, want exactly Min (%s)", d, b.Min)
		}
	}
}
