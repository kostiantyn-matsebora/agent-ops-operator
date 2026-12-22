package sleep

import (
	"context"
	"testing"
	"time"
)

func TestCtx(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	cases := []struct {
		name string
		ctx  context.Context
		d    time.Duration
		want bool
	}{
		{"elapses", context.Background(), 5 * time.Millisecond, true},
		{"zero duration elapses", context.Background(), 0, true},
		{"already cancelled returns early", cancelled, time.Hour, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			start := time.Now()
			if got := Ctx(c.ctx, c.d); got != c.want {
				t.Fatalf("Ctx = %v, want %v", got, c.want)
			}
			if time.Since(start) > 5*time.Second {
				t.Fatal("Ctx did not return promptly")
			}
		})
	}
}

func TestCtxReturnsEarlyOnCancelMidSleep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(10*time.Millisecond, cancel)
	start := time.Now()
	if Ctx(ctx, time.Hour) {
		t.Fatal("Ctx reported a full sleep after cancellation")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("Ctx ignored cancellation")
	}
}
