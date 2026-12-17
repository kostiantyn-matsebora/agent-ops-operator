package memory_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
)

// TestClaimKeyOnAnEmptyQueuePollsUntilItsContextEnds covers claimKey's own
// blocking wait (design conversation-inputs-on-convoy-queues, D3): with
// nothing ever submitted, it must keep polling every defaultPollInterval
// (the select's timer.C branch) rather than return at once or hang past its
// own ctx.
func TestClaimKeyOnAnEmptyQueuePollsUntilItsContextEnds(t *testing.T) {
	bus := memory.Open()
	kc, ok := bus.(commandbus.KeyClaimer)
	if !ok {
		t.Fatal("memory's own bus must implement KeyClaimer")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := kc.ClaimKey(ctx, "conv", "key-claimkey-empty", "test")
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ClaimKey on an empty queue: err = %v, want context.DeadlineExceeded", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("ClaimKey on an empty queue took %v, want well under its own context's deadline margin", elapsed)
	}
}

// TestClaimKeyWakesAsSoonAsItsKeyIsSubmitted covers the select's waitCh
// branch: a ClaimKey already blocked on an empty key must be woken by a
// later Submit of that same key, rather than wait out the full poll
// interval.
func TestClaimKeyWakesAsSoonAsItsKeyIsSubmitted(t *testing.T) {
	bus := memory.Open()
	kc, ok := bus.(commandbus.KeyClaimer)
	if !ok {
		t.Fatal("memory's own bus must implement KeyClaimer")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result := make(chan commandbus.Task, 1)
	errCh := make(chan error, 1)
	go func() {
		task, err := kc.ClaimKey(ctx, "conv", "key-claimkey-wake", "test")
		if err != nil {
			errCh <- err
			return
		}
		result <- task
	}()

	// Give the goroutine time to start blocking before anything exists to
	// claim, then submit well inside one poll interval.
	time.Sleep(20 * time.Millisecond)
	start := time.Now()
	submitted, err := bus.Submit(context.Background(), commandbus.SubmitRequest{
		Queue: "conv", Kind: commandbus.KindDefault,
		CommandID: "cmd-claimkey-wake", Key: "key-claimkey-wake",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	select {
	case claimed := <-result:
		if claimed.UID != submitted.UID {
			t.Fatalf("claimed %s, want %s", claimed.UID, submitted.UID)
		}
		if elapsed := time.Since(start); elapsed > 150*time.Millisecond {
			t.Fatalf("ClaimKey took %v to wake after its key's submit, want well under one poll interval", elapsed)
		}
	case err := <-errCh:
		t.Fatalf("ClaimKey: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("ClaimKey never returned after its key was submitted")
	}
}
