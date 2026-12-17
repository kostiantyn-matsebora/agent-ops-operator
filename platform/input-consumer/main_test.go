package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRunExitsNonZeroOnAnUnusableConfiguration(t *testing.T) {
	t.Setenv(envControlURL, "")
	t.Setenv(envConvo, "")
	t.Setenv(envPod, "")
	if got := run(); got != 1 {
		t.Fatalf("run() = %d, want 1", got)
	}
}

func TestRealClockSleepEndsEarlyWithItsContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := (realClock{}).Sleep(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("Sleep = %v", err)
	}
	if err := (realClock{}).Sleep(context.Background(), 0); err != nil {
		t.Fatalf("a zero sleep = %v", err)
	}
	if err := (realClock{}).Sleep(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("Sleep = %v", err)
	}
	if (realClock{}).Now().IsZero() {
		t.Fatal("no time")
	}
	select {
	case <-(realClock{}).After(time.Millisecond):
	case <-time.After(waitLimit):
		t.Fatal("After never fired")
	}
}
