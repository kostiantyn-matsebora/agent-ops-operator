package pending

import (
	"testing"
	"time"
)

var t0 = time.Unix(10000, 0)

func TestClosingWindow(t *testing.T) {
	cases := []struct {
		name   string
		waited time.Duration
		want   time.Duration
	}{
		{"zero floors", 0, 30 * time.Second},
		{"short floors", 60 * time.Second, 30 * time.Second},
		{"at floor boundary", 90 * time.Second, 30 * time.Second},
		{"a third", 3 * time.Minute, time.Minute},
		{"long", 10 * time.Minute, 10 * time.Minute / 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ClosingWindow(c.waited); got != c.want {
				t.Fatalf("ClosingWindow(%s) = %s, want %s", c.waited, got, c.want)
			}
		})
	}
}

func TestClosingSince(t *testing.T) {
	now := t0.Add(3 * time.Minute)
	if got, want := ClosingSince(t0, now), now.Add(-time.Minute); !got.Equal(want) {
		t.Fatalf("ClosingSince = %s, want %s", got, want)
	}
}

func TestStillRecurring(t *testing.T) {
	now := t0.Add(3 * time.Minute) // closing part began at t0+2m
	cases := []struct {
		name    string
		last    time.Time
		want    bool
		arrived bool
	}{
		{"never recurred", t0, false, false},
		{"recurred early then stopped", t0.Add(time.Minute), false, false},
		{"exactly at closing start", t0.Add(2 * time.Minute), true, true},
		{"recurring at close", now, true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := StillRecurring(t0, c.last, now); got != c.want {
				t.Fatalf("StillRecurring = %v, want %v", got, c.want)
			}
			if got := ArrivedInClosing(t0, c.last, now); got != c.arrived {
				t.Fatalf("ArrivedInClosing = %v, want %v", got, c.arrived)
			}
		})
	}
}

func TestDueAt(t *testing.T) {
	dwell := 10 * time.Minute
	deadline := t0.Add(dwell)
	cases := []struct {
		name              string
		dwell             time.Duration
		deadline          time.Time
		members, escalate int
		want              time.Time
	}{
		{"below threshold waits full", dwell, deadline, 2, 3, deadline},
		{"at threshold a quarter", dwell, deadline, 3, 3, t0.Add(150 * time.Second)},
		{"short dwell floors at a minute", 2 * time.Minute, t0.Add(2 * time.Minute), 3, 3, t0.Add(time.Minute)},
		{"floor never exceeds dwell", 30 * time.Second, t0.Add(30 * time.Second), 1, 1, t0.Add(30 * time.Second)},
		{"earlier deadline wins", dwell, t0.Add(time.Minute), 3, 3, t0.Add(time.Minute)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := DueAt(t0, c.deadline, c.dwell, c.members, c.escalate); !got.Equal(c.want) {
				t.Fatalf("DueAt = %s, want %s", got.Sub(t0), c.want.Sub(t0))
			}
		})
	}
}

func TestQuiet(t *testing.T) {
	cases := []struct{ dwell, want time.Duration }{
		{0, time.Minute},
		{30 * time.Second, time.Minute},
		{time.Minute, time.Minute},
		{10 * time.Minute, 10 * time.Minute},
	}
	for _, c := range cases {
		if got := Quiet(c.dwell); got != c.want {
			t.Fatalf("Quiet(%s) = %s, want %s", c.dwell, got, c.want)
		}
	}
}

func TestRefractory(t *testing.T) {
	r := Refractory{}
	if r.Suppressed("k", t0, time.Minute) {
		t.Fatal("unknown key suppressed")
	}
	r.Mark("k", t0)
	cases := []struct {
		name  string
		at    time.Duration
		dwell time.Duration
		want  bool
	}{
		{"inside floor", 30 * time.Second, 10 * time.Second, true},
		{"after floor short dwell", time.Minute, 10 * time.Second, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := r.Suppressed("k", t0.Add(c.at), c.dwell); got != c.want {
				t.Fatalf("Suppressed = %v, want %v", got, c.want)
			}
		})
	}
	if _, ok := r["k"]; ok {
		t.Fatal("expired record not deleted")
	}
	r.Mark("k", t0)
	if !r.Suppressed("k", t0.Add(5*time.Minute), 10*time.Minute) {
		t.Fatal("long dwell should still suppress")
	}
}

func TestRefractoryMarkPrunes(t *testing.T) {
	r := Refractory{}
	r.Mark("old", t0)
	r.Mark("new", t0.Add(2*time.Hour))
	if _, ok := r["old"]; ok {
		t.Fatal("old record not pruned")
	}
	if _, ok := r["new"]; !ok {
		t.Fatal("new record missing")
	}
}
