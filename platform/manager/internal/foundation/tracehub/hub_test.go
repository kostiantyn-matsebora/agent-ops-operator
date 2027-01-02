package tracehub

import (
	"context"
	"testing"
	"time"
)

// waitDeadline bounds every "does this arrive" wait below — a condition
// with a deadline, never a bare time.Sleep (go.md).
const waitDeadline = time.Second

func allowAll(context.Context, string) bool { return true }

func allow(conversation string) Reach {
	return func(_ context.Context, c string) bool { return c == conversation }
}

func TestSubscribeReceivesAPublishedEventItsReachAdmits(t *testing.T) {
	t.Parallel()
	h := New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub := h.Subscribe(ctx, allow("conv-a"))

	h.Publish(context.Background(), Event{Conversation: "conv-a", Data: []byte("1")})

	select {
	case ev := <-sub:
		if string(ev.Data) != "1" {
			t.Fatalf("data = %q", ev.Data)
		}
	case <-time.After(waitDeadline):
		t.Fatal("event never arrived")
	}
}

func TestSubscribeNeverReceivesAnEventItsReachDenies(t *testing.T) {
	t.Parallel()
	h := New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub := h.Subscribe(ctx, allow("conv-a"))

	h.Publish(context.Background(), Event{Conversation: "conv-b", Data: []byte("1")})

	select {
	case ev := <-sub:
		t.Fatalf("a denied conversation's event must never arrive, got %q", ev.Data)
	case <-time.After(50 * time.Millisecond):
	}
}

// A late subscriber — one that subscribes AFTER a publish — never sees it:
// the hub keeps no backlog and no replay (design D3/D4).
func TestALateSubscriberReceivesNothingPublishedBeforeItSubscribed(t *testing.T) {
	t.Parallel()
	h := New()
	h.Publish(context.Background(), Event{Conversation: "conv-a", Data: []byte("before")})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub := h.Subscribe(ctx, allowAll)

	h.Publish(context.Background(), Event{Conversation: "conv-a", Data: []byte("after")})

	select {
	case ev := <-sub:
		if string(ev.Data) != "after" {
			t.Fatalf("data = %q, want only what was published after subscribing", ev.Data)
		}
	case <-time.After(waitDeadline):
		t.Fatal("the post-subscribe event never arrived")
	}
	select {
	case ev := <-sub:
		t.Fatalf("a second event arrived unexpectedly: %q", ev.Data)
	case <-time.After(50 * time.Millisecond):
	}
}

// A subscriber whose own queue is full drops the overflow rather than ever
// block Publish (design D3/D7, OPS-27) — and a second, unrelated subscriber
// is unaffected.
func TestASlowSubscriberDropsWithoutBlockingPublishOrOtherSubscribers(t *testing.T) {
	t.Parallel()
	h := New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_ = h.Subscribe(ctx, allowAll) // the slow subscriber: never drained below
	fast := h.Subscribe(ctx, allowAll)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < QueueSize+10; i++ {
			h.Publish(context.Background(), Event{Conversation: "conv-a", Data: []byte{byte(i)}})
		}
	}()
	select {
	case <-done:
	case <-time.After(waitDeadline):
		t.Fatal("Publish blocked on the slow subscriber's full queue")
	}

	drained := 0
	for {
		select {
		case <-fast:
			drained++
		case <-time.After(50 * time.Millisecond):
			if drained == 0 {
				t.Fatal("the fast subscriber received nothing")
			}
			return
		}
	}
}

func TestPublishOnANilHubNeverPanics(t *testing.T) {
	t.Parallel()
	var h *Hub
	h.Publish(context.Background(), Event{Conversation: "conv-a"})
}

func TestSubscribeOnANilHubReturnsANilChannelRatherThanPanicking(t *testing.T) {
	t.Parallel()
	var h *Hub
	sub := h.Subscribe(context.Background(), allowAll)
	select {
	case <-sub:
		t.Fatal("a nil hub's subscription must never deliver anything")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestSubscribeWithNoReachReturnsANilChannel(t *testing.T) {
	t.Parallel()
	h := New()
	sub := h.Subscribe(context.Background(), nil)
	select {
	case <-sub:
		t.Fatal("a subscription with no reach must never deliver anything")
	case <-time.After(50 * time.Millisecond):
	}
}

// A subscriber whose context ends stops receiving: it is removed from the
// fan-out, not merely abandoned by its own caller. Deregistration races its
// own cancel, so the assertion keeps publishing across the whole wait
// window rather than reaching into the hub's own bookkeeping — an event
// landing while deregistration is still in flight is expected, but none may
// arrive in the window's SECOND HALF, by which point it must have landed.
func TestAnEndedSubscriptionStopsReceiving(t *testing.T) {
	t.Parallel()
	h := New()
	ctx, cancel := context.WithCancel(context.Background())
	sub := h.Subscribe(ctx, allowAll)
	cancel()

	publish := time.NewTicker(10 * time.Millisecond)
	defer publish.Stop()
	deadline := time.After(waitDeadline)
	halfway := time.After(waitDeadline / 2)
	settled := false
	for {
		select {
		case <-publish.C:
			h.Publish(context.Background(), Event{Conversation: "conv-a", Data: []byte("x")})
		case <-halfway:
			settled = true
		case ev := <-sub:
			if settled {
				t.Fatalf("an ended subscription must never receive once settled, got %q", ev.Data)
			}
		case <-deadline:
			return
		}
	}
}
