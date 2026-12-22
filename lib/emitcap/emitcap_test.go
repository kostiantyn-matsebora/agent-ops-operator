package emitcap

import (
	"testing"
	"time"
)

func TestNewDefaultsLimit(t *testing.T) {
	for _, limit := range []int{0, -5} {
		if got := New(limit).limit; got != DefaultPerMin {
			t.Fatalf("New(%d).limit = %d, want %d", limit, got, DefaultPerMin)
		}
	}
	if got := New(7).limit; got != 7 {
		t.Fatalf("limit = %d, want 7", got)
	}
}

func TestAllow(t *testing.T) {
	type call struct {
		source      string
		n           int
		advance     time.Duration
		wantAllowed int
		wantClipped int
	}
	cases := []struct {
		name  string
		limit int
		calls []call
	}{
		{"under cap untouched", 5, []call{{"a", 3, 0, 3, 0}}},
		{"exactly at cap", 5, []call{{"a", 5, 0, 5, 0}}},
		{"partial clip keeps a prefix", 5, []call{{"a", 8, 0, 5, 3}}},
		{"over cap clips everything and accumulates", 2, []call{
			{"a", 2, 0, 2, 0},
			{"a", 3, 0, 0, 3},
			{"a", 4, 0, 0, 7},
		}},
		{"sources are independent", 2, []call{
			{"a", 2, 0, 2, 0},
			{"b", 2, 0, 2, 0},
		}},
		{"window rolls over", 2, []call{
			{"a", 5, 0, 2, 3},
			{"a", 1, Window, 1, 0},
		}},
		{"inside window does not roll", 2, []call{
			{"a", 2, 0, 2, 0},
			{"a", 1, Window - time.Second, 0, 1},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := New(tc.limit)
			now := time.Unix(1000, 0)
			c.now = func() time.Time { return now }
			for i, cl := range tc.calls {
				now = now.Add(cl.advance)
				a, clipped := c.Allow(cl.source, cl.n)
				if a != cl.wantAllowed || clipped != cl.wantClipped {
					t.Fatalf("call %d: Allow = (%d,%d), want (%d,%d)", i, a, clipped, cl.wantAllowed, cl.wantClipped)
				}
			}
		})
	}
}
