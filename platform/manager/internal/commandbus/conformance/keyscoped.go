package conformance

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
)

// Scenarios of ClaimKey (the optional interface beside Renewer) and Purge
// (on Bus itself), added for the per-conversation input queue (design
// conversation-inputs-on-convoy-queues, D3/D5): a claim scoped to one key
// must never see another key's task, and discarding a key's waiting tasks
// must never look like one of them succeeded.

// claimKeyer skips the test on a backend that does not implement
// commandbus.KeyClaimer — "a backend with no such need need not implement
// it" (KeyClaimer's own doc comment).
func claimKeyer(t *testing.T, bus commandbus.Bus) commandbus.KeyClaimer {
	t.Helper()
	kc, ok := bus.(commandbus.KeyClaimer)
	if !ok {
		t.Skip("this backend does not implement KeyClaimer")
	}
	return kc
}

func testKeyClaimIgnoresOtherKeys(t *testing.T, open func() Backing, d commandbus.Declaration, queue commandbus.Queue) {
	t.Helper()
	if d.Policy.DeliveryTTL > 0 {
		t.Skip("a hand-over queue is claimed through Acknowledge, never ClaimKey")
	}
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Bus()
	kc := claimKeyer(t, bus)

	other, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-other", "key-other"))
	mustNoErr(t, err, "Submit other key")
	mine, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-mine", "key-mine"))
	mustNoErr(t, err, "Submit this key")

	claimed, err := kc.ClaimKey(ctx, queue, "key-mine", "c1")
	mustNoErr(t, err, "ClaimKey")
	if claimed.UID != mine.UID {
		t.Fatalf("ClaimKey on key-mine returned %s, want %s", claimed.UID, mine.UID)
	}
	// The other key's message was never a candidate: still queued, untouched.
	got, err := bus.GetTask(ctx, other.UID)
	mustNoErr(t, err, "GetTask other")
	if got.State != commandbus.StateQueued {
		t.Fatalf("a claim scoped to one key moved another key's task: %+v", got)
	}
}

func testKeyClaimOneInFlightPerKey(t *testing.T, open func() Backing, d commandbus.Declaration, queue commandbus.Queue) {
	t.Helper()
	if d.Policy.DeliveryTTL > 0 {
		t.Skip("a hand-over queue is claimed through Acknowledge, never ClaimKey")
	}
	const key = commandbus.Key("key-serial-scoped")
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Bus()
	kc := claimKeyer(t, bus)

	first, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-key-first", key))
	mustNoErr(t, err, msgSubmit1)
	second, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-key-second", key))
	mustNoErr(t, err, msgSubmit2)

	claimed, err := kc.ClaimKey(ctx, queue, key, "c1")
	mustNoErr(t, err, "ClaimKey first")
	if claimed.UID != first.UID {
		t.Fatalf("claimed %s, want %s", claimed.UID, first.UID)
	}

	// The key's one message is already Running: a second ClaimKey of the same
	// key must not hand out the second task while it waits.
	raceCtx, raceCancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer raceCancel()
	if raced, raceErr := kc.ClaimKey(raceCtx, queue, key, "c2"); raceErr == nil {
		t.Fatalf("a second ClaimKey on a key still running returned %+v", raced)
	}

	mustNoErr(t, bus.Settle(ctx, claimed.UID, claimed.Lease.Token), "Settle first")
	freed, err := kc.ClaimKey(ctx, queue, key, "c1")
	mustNoErr(t, err, "ClaimKey after settling the first")
	if freed.UID != second.UID {
		t.Fatalf("claimed %s after settling the first, want %s", freed.UID, second.UID)
	}
}

// testClaimKeyNeedsNonHandover is the ClaimKey-side mirror of
// testAcknowledgeNeedsHandover: a hand-over queue's own claim is
// Acknowledge, never ClaimKey.
func testClaimKeyNeedsNonHandover(t *testing.T, open func() Backing, d commandbus.Declaration, queue commandbus.Queue) {
	t.Helper()
	if d.Policy.DeliveryTTL <= 0 {
		t.Skip("only a hand-over queue refuses ClaimKey")
	}
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Bus()
	kc := claimKeyer(t, bus)
	if _, err := kc.ClaimKey(ctx, queue, "key-a", "c1"); !errors.Is(err, commandbus.ErrInvalidRequest) {
		t.Fatalf("ClaimKey on a hand-over queue = %v, want ErrInvalidRequest", err)
	}
}

func testPurgeDiscardsWaitingTasks(t *testing.T, open func() Backing, d commandbus.Declaration, queue commandbus.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Bus()

	task, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-purge-waiting", "key-purge-waiting"))
	mustNoErr(t, err, "Submit")

	mustNoErr(t, bus.Purge(ctx, queue, "key-purge-waiting"), "Purge")
	if _, getErr := bus.GetTask(ctx, task.UID); !errors.Is(getErr, commandbus.ErrNotFound) {
		t.Fatalf("GetTask of a purged task = %v, want ErrNotFound", getErr)
	}
	stats, err := bus.Stats(ctx, queue, d.Kind)
	mustNoErr(t, err, "Stats")
	if stats.Pending != 0 {
		t.Fatalf("Stats after a purge still counts %d pending", stats.Pending)
	}
}

func testPurgeLeavesOtherKeysAlone(t *testing.T, open func() Backing, d commandbus.Declaration, queue commandbus.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Bus()

	gone, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-purge-gone", "key-purge-gone"))
	mustNoErr(t, err, "Submit the key being purged")
	kept, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-purge-kept", "key-purge-kept"))
	mustNoErr(t, err, "Submit an unrelated key")

	mustNoErr(t, bus.Purge(ctx, queue, "key-purge-gone"), "Purge")
	if _, getErr := bus.GetTask(ctx, gone.UID); !errors.Is(getErr, commandbus.ErrNotFound) {
		t.Fatalf("GetTask of the purged key = %v, want ErrNotFound", getErr)
	}
	got, err := bus.GetTask(ctx, kept.UID)
	mustNoErr(t, err, "GetTask of the unrelated key")
	if got.State != commandbus.StateQueued {
		t.Fatalf("purging one key moved another key's task: %+v", got)
	}
}

// testPurgeRecordsNoSuccess is Purge's central guarantee: discarding a task
// must never leave behind the mark a SUCCEEDED task leaves, which would
// wrongly suppress a resubmit under the same CommandID within the queue's
// dedup window.
func testPurgeRecordsNoSuccess(t *testing.T, open func() Backing, d commandbus.Declaration, queue commandbus.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Bus()
	request := req(queue, d.Kind, "cmd-purge-resubmit", "key-purge-resubmit")

	first, err := bus.Submit(ctx, request)
	mustNoErr(t, err, msgSubmit1)
	mustNoErr(t, bus.Purge(ctx, queue, "key-purge-resubmit"), "Purge")

	second, err := bus.Submit(ctx, request)
	mustNoErr(t, err, msgSubmit2)
	if second.UID == first.UID {
		t.Fatalf("a resubmit after a purge was suppressed, as a succeeded task's dedup mark would suppress it")
	}
	if second.State != commandbus.StateQueued {
		t.Fatalf("the resubmit after a purge = %v, want a fresh Queued task", second.State)
	}
}

// testPurgeOfAnEmptyKeyIsANoOp pins Purge's idempotence: a key with nothing
// on it, purged twice over, is neither an error nor a leak.
func testPurgeOfAnEmptyKeyIsANoOp(t *testing.T, open func() Backing, d commandbus.Declaration, queue commandbus.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Bus()
	mustNoErr(t, bus.Purge(ctx, queue, "key-never-submitted"), "Purge of a key that was never submitted")
	mustNoErr(t, bus.Purge(ctx, queue, "key-never-submitted"), "a second Purge of the same empty key")
}

// keyLister skips the test on a backend that does not implement
// commandbus.KeyLister — "a backend with no narrower listing to offer need
// not implement it" (KeyLister's own doc comment).
func keyLister(t *testing.T, bus commandbus.Bus) commandbus.KeyLister {
	t.Helper()
	kl, ok := bus.(commandbus.KeyLister)
	if !ok {
		t.Skip("this backend does not implement KeyLister")
	}
	return kl
}

// testListKeySeesEveryTaskBehindAnUnsettledHead is ListKey's whole reason to
// exist: a second task of a key, queued behind a first one still running,
// is invisible to Peek (and so to convinput.Waiting) but must not be
// invisible to ListKey, or releaseInputBlobs would still miss exactly the
// blob Purge is about to discard with it.
func testListKeySeesEveryTaskBehindAnUnsettledHead(t *testing.T, open func() Backing, d commandbus.Declaration, queue commandbus.Queue) {
	t.Helper()
	if d.Policy.DeliveryTTL > 0 {
		t.Skip("a hand-over queue has no unclaimed head to stack behind")
	}
	const key = commandbus.Key("key-listkey-stacked")
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Bus()
	kl := keyLister(t, bus)

	first, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-listkey-first", key))
	mustNoErr(t, err, msgSubmit1)
	second, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-listkey-second", key))
	mustNoErr(t, err, msgSubmit2)

	claimed, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim the head")
	if claimed.UID != first.UID {
		t.Fatalf("Claim returned %s, want the head %s", claimed.UID, first.UID)
	}
	peeked, err := bus.Peek(ctx, queue, 10)
	mustNoErr(t, err, "Peek")
	for i := range peeked {
		if peeked[i].Key == key {
			t.Fatalf("Peek saw %s of a key whose head is still running, want none", peeked[i].UID)
		}
	}

	listed, err := kl.ListKey(ctx, queue, key)
	mustNoErr(t, err, "ListKey")
	if len(listed) != 2 {
		t.Fatalf("ListKey returned %d tasks, want 2 (the running head and the one stacked behind it)", len(listed))
	}
	if listed[0].UID != first.UID || listed[1].UID != second.UID {
		t.Fatalf("ListKey returned %s, %s, want %s, %s in line order", listed[0].UID, listed[1].UID, first.UID, second.UID)
	}
	if listed[0].State != commandbus.StateRunning {
		t.Fatalf("ListKey's first task state = %v, want Running", listed[0].State)
	}
}

// testListKeyExcludesASucceededTask mirrors Purge's own guarantee: a
// succeeded task is not live, and must not be handed to a caller about to
// treat everything ListKey returns as still waiting to be discarded.
func testListKeyExcludesASucceededTask(t *testing.T, open func() Backing, d commandbus.Declaration, queue commandbus.Queue) {
	t.Helper()
	if d.Policy.DeliveryTTL > 0 {
		t.Skip("a hand-over queue settles through Acknowledge/DONE, covered by the handover scenarios")
	}
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Bus()
	kl := keyLister(t, bus)

	task, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-listkey-succeeded", "key-listkey-succeeded"))
	mustNoErr(t, err, "Submit")
	claimed, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim")
	mustNoErr(t, bus.Settle(ctx, claimed.UID, claimed.Lease.Token), "Settle")

	listed, err := kl.ListKey(ctx, queue, "key-listkey-succeeded")
	mustNoErr(t, err, "ListKey")
	for i := range listed {
		if listed[i].UID == task.UID {
			t.Fatalf("ListKey returned a succeeded task %s, want it excluded", listed[i].UID)
		}
	}
}

// testListKeyIgnoresOtherKeys is ListKey's own key-scoping guarantee,
// mirroring testKeyClaimIgnoresOtherKeys and testPurgeLeavesOtherKeysAlone.
func testListKeyIgnoresOtherKeys(t *testing.T, open func() Backing, d commandbus.Declaration, queue commandbus.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Bus()
	kl := keyLister(t, bus)

	_, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-listkey-other", "key-listkey-other"))
	mustNoErr(t, err, "Submit other key")
	mine, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-listkey-mine", "key-listkey-mine"))
	mustNoErr(t, err, "Submit this key")

	listed, err := kl.ListKey(ctx, queue, "key-listkey-mine")
	mustNoErr(t, err, "ListKey")
	if len(listed) != 1 || listed[0].UID != mine.UID {
		t.Fatalf("ListKey of key-listkey-mine = %+v, want only %s", listed, mine.UID)
	}
}

// testDeadLettersNameTheKeyAndTheLapse is what lets a conversation notice an
// input whose holder vanished on every attempt: nobody called Fail, the leases
// lapsed, and the task is dead with no report from any consumer. DeadLetters is
// the read that finds it, by its Key, and its Detail says it was lost rather
// than reported.
func testDeadLettersNameTheKeyAndTheLapse(t *testing.T, open func() Backing, d commandbus.Declaration, queue commandbus.Queue) {
	t.Helper()
	if d.Policy.Attempts <= 0 || d.Policy.DeliveryTTL > 0 {
		t.Skip("needs a queue that retries a bounded number of times and redelivers a lapsed lease")
	}
	const key = commandbus.Key("key-dead-lapsed")
	ctx, cancel := withTimeout()
	defer cancel()
	b := open()
	bus := b.Bus()

	task, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-dead-lapsed", key))
	mustNoErr(t, err, "Submit")
	for attempt := 1; attempt <= d.Policy.Attempts; attempt++ {
		_, claimErr := bus.Claim(ctx, queue, "c1")
		mustNoErr(t, claimErr, "Claim a lapsing attempt")
		b.Advance(b.LeaseDuration() + time.Second)
	}

	dead, err := bus.DeadLetters(ctx, queue)
	mustNoErr(t, err, "DeadLetters")
	got := deadByUID(dead, task.UID)
	if got == nil {
		t.Fatalf("DeadLetters did not list %s after %d lapsed leases: %+v", task.UID, d.Policy.Attempts, dead)
	}
	assertLapsedDeath(t, *got, key, d.Policy.Attempts)
}

func deadByUID(dead []commandbus.Task, uid string) *commandbus.Task {
	for i := range dead {
		if dead[i].UID == uid {
			return &dead[i]
		}
	}
	return nil
}

// assertLapsedDeath holds a dead task to what a conversation needs to report
// it: its key, how many attempts it had, that the last lapsed, and what it carried.
func assertLapsedDeath(t *testing.T, got commandbus.Task, key commandbus.Key, attempts int) {
	t.Helper()
	if got.Key != key || got.Attempt != attempts || got.MaxAttempts != attempts {
		t.Fatalf("dead task = key %q attempt %d of %d, want %q on attempt %d of %d",
			got.Key, got.Attempt, got.MaxAttempts, key, attempts, attempts)
	}
	if got.Detail != commandbus.DetailLeaseLapsed {
		t.Fatalf("Detail = %q, want %q", got.Detail, commandbus.DetailLeaseLapsed)
	}
	if len(got.Payload) == 0 {
		t.Fatal("a dead task lost its payload, so the input it carried cannot be shown")
	}
}
