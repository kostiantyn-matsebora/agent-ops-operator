package handler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain"
	signalstore "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// scriptedWindow is a Collection[CooldownWindow] whose read is scripted; anything
// else is a nil-embedded panic, so a test learns of an unexpected call.
type scriptedWindow struct {
	state.Collection[signalstore.CooldownWindow]
	reads  int
	err    error
	blocks bool
}

func (w *scriptedWindow) Get(ctx context.Context, _ state.Key) (signalstore.CooldownWindow, state.Revision, error) {
	w.reads++
	if w.blocks {
		<-ctx.Done()
		return signalstore.CooldownWindow{}, "", ctx.Err()
	}
	return signalstore.CooldownWindow{}, "", w.err
}

func sourceWithHours(hours int32) *agentopsv1alpha1.SignalSource {
	src := &agentopsv1alpha1.SignalSource{}
	src.Name = "s"
	src.Spec.CooldownHours = hours
	return src
}

func TestRecoverCooldownSkipsTheReadWhenTheWindowIsOff(t *testing.T) {
	store := &scriptedWindow{err: errors.New("store down")}
	h := &Consumer{CooldownWindows: store}
	// a chat source defaults the window off: a store error must not fail it
	if cd, err := h.recoverCooldown(context.Background(), sourceWithHours(0), domain.KindChat); err != nil || cd == nil {
		t.Fatalf("chat window off: %v, %v, want a built window", cd, err)
	}
	if store.reads != 0 {
		t.Fatalf("store read %d times for a disabled window, want none", store.reads)
	}
	// a window that is on still fails the pass: a restart must not re-open ids
	if cd, err := h.recoverCooldown(context.Background(), sourceWithHours(0), "alert"); err == nil || cd != nil {
		t.Fatalf("alert window on: %v, %v, want the store error", cd, err)
	}
}

func TestRecoverCooldownReadIsBounded(t *testing.T) {
	old := cooldownReadTimeout
	cooldownReadTimeout = 50 * time.Millisecond
	defer func() { cooldownReadTimeout = old }()
	h := &Consumer{CooldownWindows: &scriptedWindow{blocks: true}}
	done := make(chan error, 1)
	go func() {
		_, err := h.recoverCooldown(context.Background(), sourceWithHours(1), "alert")
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want the deadline", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a hung store read was not bounded")
	}
}
