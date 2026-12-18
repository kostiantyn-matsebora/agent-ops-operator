package nats

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
)

// A conversation input is held by whoever claimed it. These tests are the
// competing-consumers contract for that family (design
// conversation-inputs-on-convoy-queues D6): a holder that vanishes returns the
// input within ONE bus-wide lease, and a holder that renews keeps it. They run
// on the shipped inventory, not the time-scaled one, because the shipped
// inventory is where a per-family ack wait once hid a 70 minute hole.

const inQueue commandbus.Queue = "in.conversation"

// openShipped opens a bus on the shipped inventory with an explicit bus-wide
// lease, as the manager does.
func openShipped(t *testing.T, scope string, lease time.Duration) *Bus {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	b, err := Open(ctx, testConn, scope,
		WithInventory(commandbus.DefaultInventory()),
		WithLeaseDuration(lease), WithSweepInterval(time.Hour))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(b.Close)
	return b
}

func submitInput(t *testing.T, b *Bus, id, key string) commandbus.Task {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	task, err := b.Submit(ctx, commandbus.SubmitRequest{
		Queue: inQueue, CommandID: commandbus.CommandID(id), Key: commandbus.Key(key), Payload: []byte(id),
	})
	if err != nil {
		t.Fatalf("Submit %s: %v", id, err)
	}
	return task
}

// claimWithin claims key's next input, failing if nothing arrives in d.
func claimWithin(t *testing.T, b *Bus, key, holder string, d time.Duration) commandbus.Task {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	task, err := b.ClaimKey(ctx, inQueue, commandbus.Key(key), holder)
	if err != nil {
		t.Fatalf("claim of %q by %s within %s: %v", key, holder, d, err)
	}
	return task
}

// claimNothing asserts a claim of key returns nothing within d.
func claimNothing(t *testing.T, b *Bus, key, holder string, d time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	task, err := b.ClaimKey(ctx, inQueue, commandbus.Key(key), holder)
	if err == nil {
		t.Fatalf("claim of %q by %s returned task %s, want nothing", key, holder, task.UID)
	}
}

// 5.1 — An abandoned pull holds nothing. A pod's poll ends, its fetch is still
// open on the broker, and an input submitted in that window used to be handed
// to a reader that had left, then held for a whole lease.
func TestAnAbandonedPullDoesNotHoldTheNextInput(t *testing.T) {
	b := openShipped(t, newScope(t), time.Minute)

	// the caller leaves while its pull is still open on the broker
	gone, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := b.ClaimKey(gone, inQueue, "conv-abandoned", "pod-a"); err == nil {
		t.Fatal("the claim of an empty key returned a task")
	}

	submitInput(t, b, "member-result-1", "conv-abandoned")

	// the next pod asks. It must not wait out the lease for a message handed
	// to a reader that is gone.
	got := claimWithin(t, b, "conv-abandoned", "pod-b", 4*time.Second)
	if got.Key != "conv-abandoned" {
		t.Fatalf("claimed key %q", got.Key)
	}
}

// 5.2 — A holder that claims and then vanishes (a dropped connection, a
// crashed process) returns the input within one bus-wide lease, not the family's
// own much longer wait.
func TestAVanishedHolderReturnsTheInputWithinOneLease(t *testing.T) {
	const lease = time.Second
	b := openShipped(t, newScope(t), lease)

	submitInput(t, b, "i1", "conv-vanish")
	first := claimWithin(t, b, "conv-vanish", "pod-a", 3*time.Second)
	// pod-a never renews and never settles: its connection dropped.

	start := time.Now()
	second := claimWithin(t, b, "conv-vanish", "pod-b", 5*lease)
	if second.UID != first.UID {
		t.Fatalf("a different task came back: %s then %s", first.UID, second.UID)
	}
	if elapsed := time.Since(start); elapsed > 4*lease {
		t.Fatalf("the input took %s to come back, want about one lease (%s)", elapsed, lease)
	}
	if second.Attempt != first.Attempt+1 {
		t.Fatalf("attempt %d then %d, want the attempt number to grow by one", first.Attempt, second.Attempt)
	}
}

// 5.2 — The same vanished-holder recovery, but through repeated SHORT polls
// rather than one long-lived claim: GET /work's long poll never holds one
// ClaimKey call open for a whole lease, it calls ClaimKey again every wait
// seconds (often 1s), well under claimKeyFetchWait. A caller whose own ctx
// ends before claimKeyFetchWait used to leave its pull registered at the
// broker past that ctx's own lifetime, so several such abandoned pulls could
// stack against the key's one-in-flight consumer, and the vanished holder's
// redelivered input could bounce among them indefinitely instead of ever
// reaching the next live poll.
func TestAVanishedHolderReturnsTheInputAcrossRepeatedShortPolls(t *testing.T) {
	const lease = 3 * time.Second
	const pollWait = time.Second
	b := openShipped(t, newScope(t), lease)

	submitInput(t, b, "i1", "conv-repeat")
	first := claimWithin(t, b, "conv-repeat", "pod-a", 3*time.Second)
	// pod-a never renews and never settles: its connection dropped.

	deadline := time.Now().Add(5 * lease)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), pollWait)
		second, err := b.ClaimKey(ctx, inQueue, "conv-repeat", "pod-b")
		cancel()
		if err == nil {
			if second.UID != first.UID {
				t.Fatalf("a different task came back: %s then %s", first.UID, second.UID)
			}
			return
		}
	}
	t.Fatalf("the input never came back to a one-second poll within %s", 5*lease)
}

// 5.2 — A consumer process that restarts returns what it held within one lease.
func TestARestartedConsumerReturnsItsInputWithinOneLease(t *testing.T) {
	const lease = time.Second
	scope := newScope(t)
	before := openShipped(t, scope, lease)

	submitInput(t, before, "i1", "conv-restart")
	held := claimWithin(t, before, "conv-restart", "pod-a", 3*time.Second)
	before.Close() // the process restarts

	after := openShipped(t, scope, lease)
	got := claimWithin(t, after, "conv-restart", "pod-a", 5*lease)
	if got.UID != held.UID {
		t.Fatalf("a different task came back: %s then %s", held.UID, got.UID)
	}
}

// A holder that renews keeps its input however long the run lasts.
func TestARenewingHolderKeepsItsInputPastTheLease(t *testing.T) {
	const lease = time.Second
	b := openShipped(t, newScope(t), lease)

	submitInput(t, b, "i1", "conv-renew")
	held := claimWithin(t, b, "conv-renew", "pod-a", 3*time.Second)

	deadline := time.Now().Add(4 * lease)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		err := b.Renew(ctx, held.UID, held.Lease.Token)
		cancel()
		if err != nil {
			t.Fatalf("renew: %v", err)
		}
		time.Sleep(lease / 3)
	}
	claimNothing(t, b, "conv-renew", "pod-b", lease/2)
	if err := b.Settle(context.Background(), held.UID, held.Lease.Token); err != nil && !errors.Is(err, commandbus.ErrLeaseLost) {
		t.Fatalf("settle: %v", err)
	}
}

// A holder whose connection dropped on every attempt never reports one: the
// leases lapse and the bus dead-letters the input by itself. The conversation
// finds it through convinput.Dead, by its key and its lapse, which is what lets
// it record the failed run and tell the person (design
// conversation-inputs-on-convoy-queues, D6: never dropped silently).
func TestAnInputWhoseLeaseLapsedOnEveryAttemptIsDeadForItsConversation(t *testing.T) {
	const lease = 500 * time.Millisecond
	b := openShipped(t, newScope(t), lease)

	submitInput(t, b, "i1", "conv-dead")
	submitInput(t, b, "i2", "conv-other")
	var last commandbus.Task
	for attempt := 1; attempt <= 5; attempt++ {
		last = claimWithin(t, b, "conv-dead", "pod-a", 5*time.Second)
		if last.Attempt != attempt {
			t.Fatalf("claim %d came back as attempt %d", attempt, last.Attempt)
		}
		// pod-a never renews and never reports: the connection dropped.
	}

	deadline := time.Now().Add(5 * lease * 4)
	for {
		dead, err := convinput.Dead(context.Background(), b, "conv-dead")
		if err != nil {
			t.Fatalf("Dead: %v", err)
		}
		if len(dead) == 1 {
			got := dead[0]
			if got.UID != last.UID || got.State != commandbus.StateDead || got.Attempt != 5 || got.MaxAttempts != 5 ||
				got.Detail != commandbus.DetailLeaseLapsed {
				t.Fatalf("dead input = %+v, want %s dead on attempt 5 of 5 by a lapsed lease", got, last.UID)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the input of conv-dead never read as dead letters, got %+v", dead)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if other, err := convinput.Dead(context.Background(), b, "conv-other"); err != nil || len(other) != 0 {
		t.Fatalf("another conversation's Dead = %+v err=%v, want none", other, err)
	}
}
