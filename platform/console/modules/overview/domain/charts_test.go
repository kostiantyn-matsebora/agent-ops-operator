package domain

import (
	"testing"
	"time"
)

// stepFor must keep resolution around 200 points without going below the
// 15s floor Prometheus/VictoriaMetrics are comfortable scraping at.
func TestStepForBoundsResolution(t *testing.T) {
	if got := StepFor(5 * time.Minute); got != 15*time.Second {
		t.Fatalf("a short window must floor at 15s, got %v", got)
	}
	// a week-long window / 200 is well above the floor, and must round to a
	// clean 15s multiple rather than an odd duration
	got := StepFor(7 * 24 * time.Hour)
	if got < 15*time.Second || got%(15*time.Second) != 0 {
		t.Fatalf("want a >=15s multiple of 15s, got %v", got)
	}
}

func TestChartNamesAreSortedAndEachHasAQuery(t *testing.T) {
	names := ChartNames()
	if len(names) == 0 {
		t.Fatal("no charts offered")
	}
	for i, n := range names {
		if _, ok := ChartQuery(n); !ok {
			t.Fatalf("chart %q has no query", n)
		}
		if i > 0 && names[i-1] > n {
			t.Fatalf("charts are not sorted: %v", names)
		}
	}
	if _, ok := ChartQuery("nope"); ok {
		t.Fatal("an unknown chart must have no query")
	}
}
