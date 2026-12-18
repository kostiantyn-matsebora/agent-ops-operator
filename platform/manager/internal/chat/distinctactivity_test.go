package chat

import (
	"testing"
	"time"
)

func TestDistinctActivity(t *testing.T) {
	base := time.Date(2026, 12, 18, 10, 0, 5, 0, time.UTC)
	cases := []struct {
		name string
		prev *time.Time
		now  time.Time
		want time.Time
	}{
		{"no previous stamp keeps now", nil, base.Add(300 * time.Millisecond), base.Add(300 * time.Millisecond)},
		{"a previous second keeps now", ptr(base.Add(-time.Second)), base.Add(300 * time.Millisecond), base.Add(300 * time.Millisecond)},
		{"the same second moves one second on", ptr(base.Add(100 * time.Millisecond)), base.Add(300 * time.Millisecond), base.Add(time.Second)},
		{"a stamp already ahead is still moved past its second", ptr(base.Add(time.Second)), base.Add(1100 * time.Millisecond), base.Add(2 * time.Second)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := distinctActivity(tc.prev, tc.now)
			if !got.Equal(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			if tc.prev != nil && got.Truncate(time.Second).Equal(tc.prev.Truncate(time.Second)) {
				t.Fatalf("the stamp %v still falls in the previous second %v", got, tc.prev)
			}
		})
	}
}

func ptr(t time.Time) *time.Time { return &t }
