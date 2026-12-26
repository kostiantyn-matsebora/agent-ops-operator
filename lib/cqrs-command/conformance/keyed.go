package conformance

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/entrylog"
)

// Scenarios of the key-scoped claim and the key-scoped purge, walked per
// declared queue. A hand-over queue is claimed by acknowledgement, not by key,
// so ClaimKey is not walked for one. Purge is, for every queue.

// idleWindow is how long a claim that must return nothing is given before the
// scenario takes silence as its answer.
const idleWindow = 300 * time.Millisecond

// keyClaimer is the transport's optional key-scoped claim, or a skip.
func keyClaimer(t *testing.T, bus command.Transport) command.KeyClaimer {
	t.Helper()
	kc, ok := bus.(command.KeyClaimer)
	if !ok {
		t.Skip("this backend has no key-scoped claim")
	}
	return kc
}

// assertNothingClaimable fails when a claim of queue (any key) returns a task.
func assertNothingClaimable(ctx context.Context, t *testing.T, bus command.Transport, queue command.Queue, why string) {
	t.Helper()
	idle, cancel := context.WithTimeout(ctx, idleWindow)
	defer cancel()
	if got, err := bus.Claim(idle, queue, "idle"); err == nil {
		t.Fatalf("%s: claimed %+v, want nothing", why, got)
	}
}

// assertNothingKeyClaimable fails when a claim of key on queue returns a task.
func assertNothingKeyClaimable(ctx context.Context, t *testing.T, kc command.KeyClaimer, queue command.Queue, key command.Key) {
	t.Helper()
	idle, cancel := context.WithTimeout(ctx, idleWindow)
	defer cancel()
	if got, err := kc.ClaimKey(idle, queue, key, "idle"); err == nil {
		t.Fatalf("ClaimKey of %q claimed %+v, want nothing", key, got)
	}
}

// testClaimKeyIsKeyScoped pins that ClaimKey hands out the next message of its
// key and never another key's, however much older that one is, and that it
// keeps the key's own order.
func testClaimKeyIsKeyScoped(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	if d.Policy.DeliveryTTL > 0 {
		t.Skip("a hand-over queue is claimed by acknowledgement, not by key")
	}
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Transport()
	kc := keyClaimer(t, bus)

	other, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-kc-other", "key-kc-other"))
	mustNoErr(t, err, "Submit the other key's message, the oldest")
	first, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-kc-1", "key-kc"))
	mustNoErr(t, err, msgSubmit1)
	second, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-kc-2", "key-kc"))
	mustNoErr(t, err, msgSubmit2)

	got, err := kc.ClaimKey(ctx, queue, "key-kc", "c1")
	mustNoErr(t, err, "ClaimKey")
	if got.UID != first.UID || got.Key != "key-kc" || got.Lease == nil || got.State != command.StateRunning {
		t.Fatalf("ClaimKey = %+v, want the key's first message %s under a lease", got, first.UID)
	}
	if got.UID == other.UID {
		t.Fatalf("ClaimKey returned another key's message")
	}
	assertNothingKeyClaimable(ctx, t, kc, queue, "key-kc") // its second message waits while its first is held
	mustNoErr(t, bus.Settle(ctx, got.UID, got.Lease.Token), "Settle")

	next, err := kc.ClaimKey(ctx, queue, "key-kc", "c1")
	mustNoErr(t, err, "ClaimKey after the settle")
	if next.UID != second.UID {
		t.Fatalf("ClaimKey = %s, want the key's second message %s", next.UID, second.UID)
	}
	assertNothingKeyClaimable(ctx, t, kc, queue, "key-none")

	rest, err := bus.Claim(ctx, queue, "c2")
	mustNoErr(t, err, "Claim of the other key")
	if rest.UID != other.UID {
		t.Fatalf("Claim = %s, want the other key's message %s still waiting", rest.UID, other.UID)
	}
}

// testClaimKeyWakesOnASubmit pins that a ClaimKey already waiting on an empty
// key is handed the message the moment it is submitted.
func testClaimKeyWakesOnASubmit(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	if d.Policy.DeliveryTTL > 0 {
		t.Skip("a hand-over queue is claimed by acknowledgement, not by key")
	}
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Transport()
	kc := keyClaimer(t, bus)

	type result struct {
		task command.Task
		err  error
	}
	done := make(chan result, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		task, err := kc.ClaimKey(ctx, queue, "key-wake", "c1")
		done <- result{task, err}
	}()
	<-started
	task, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-wake", "key-wake"))
	mustNoErr(t, err, "Submit")
	select {
	case r := <-done:
		mustNoErr(t, r.err, "ClaimKey")
		if r.task.UID != task.UID {
			t.Fatalf("ClaimKey = %s, want %s", r.task.UID, task.UID)
		}
	case <-ctx.Done():
		t.Fatalf("a waiting ClaimKey was not handed a message submitted for its key")
	}
}

// testPurgeIsKeyScoped pins Purge: it discards one key's waiting messages and
// none of another's, records no success (so no entry says one succeeded and the
// command ids are free again), and is not an error on a key with nothing.
func testPurgeIsKeyScoped(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	b := open()
	bus := b.Transport()

	gone1, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-pg-1", "key-pg"))
	mustNoErr(t, err, msgSubmit1)
	gone2, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-pg-2", "key-pg"))
	mustNoErr(t, err, msgSubmit2)
	kept, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-pg-kept", "key-pg-kept"))
	mustNoErr(t, err, "Submit the other key's message")

	mustNoErr(t, bus.Purge(ctx, queue, "key-pg"), "Purge")
	mustNoErr(t, bus.Purge(ctx, queue, "key-pg"), "Purge again (nothing left is no error)")
	mustNoErr(t, bus.Purge(ctx, queue, "key-pg-never"), "Purge of a key with nothing")

	for _, uid := range []string{gone1.UID, gone2.UID} {
		if _, getErr := bus.GetTask(ctx, uid); !errors.Is(getErr, command.ErrNotFound) {
			t.Fatalf("GetTask of a purged task = %v, want ErrNotFound", getErr)
		}
	}
	if got, getErr := bus.GetTask(ctx, kept.UID); getErr != nil || got.State != command.StateQueued {
		t.Fatalf("the other key's task = %+v, %v, want it untouched and queued", got, getErr)
	}
	assertNoSuccessRecorded(t, b)
	stats, err := bus.Stats(ctx, queue, d.Kind)
	mustNoErr(t, err, "Stats")
	if stats.Pending != 1 || stats.Dead != 0 {
		t.Fatalf("Stats after the purge = %+v, want only the other key's message pending", stats)
	}

	// Nothing of the purged key is offered, and only the other key's is.
	claimed, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim")
	if claimed.UID != kept.UID {
		t.Fatalf("claimed %s after the purge, want only the other key's %s", claimed.UID, kept.UID)
	}
	assertNothingClaimable(ctx, t, bus, queue, "after the purge of the key and the claim of the other")

	// A purge is not a settle: its command id suppresses nothing.
	again, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-pg-1", "key-pg"))
	mustNoErr(t, err, "Submit a purged command id again")
	if again.UID == gone1.UID || again.State != command.StateQueued {
		t.Fatalf("a purged command id was suppressed: %+v", again)
	}
}

// assertNoSuccessRecorded fails when the backing keeps a log that holds a
// success entry. A backend that keeps no entry log has nothing to inspect, and
// its absence of a dedup mark is what the scenario's resubmit already proves.
func assertNoSuccessRecorded(t *testing.T, b Backing) {
	t.Helper()
	lb, ok := b.(LogBacking)
	if !ok {
		return
	}
	entries := lb.Entries()
	for i := range entries {
		if entries[i].Type == entrylog.TypeSucceeded {
			t.Fatalf("a purge recorded a success entry: %+v", entries[i])
		}
	}
}

// testPurgeRemovesAHeldTask pins that a task held under a lease goes with its
// key, and that its holder's late completion is refused rather than recorded.
func testPurgeRemovesAHeldTask(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	if d.Policy.DeliveryTTL > 0 {
		t.Skip("a hand-over queue's held message is its adapter's, reported through its own contract")
	}
	ctx, cancel := withTimeout()
	defer cancel()
	b := open()
	bus := b.Transport()

	_, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-ph", "key-ph"))
	mustNoErr(t, err, "Submit")
	held, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim")
	mustNoErr(t, bus.Purge(ctx, queue, "key-ph"), "Purge")

	if err := bus.Settle(ctx, held.UID, held.Lease.Token); !errors.Is(err, command.ErrNotFound) && !errors.Is(err, command.ErrLeaseLost) {
		t.Fatalf("Settle of a purged held task = %v, want it refused", err)
	}
	assertNoSuccessRecorded(t, b)
	assertNothingClaimable(ctx, t, bus, queue, "a purged held task")
}

// neverDropScenarios returns the table fresh each call: the scenarios of a
// declaration with NeverDrop set.
func neverDropScenarios() []handoverScenario {
	return []handoverScenario{
		{"a failure never drops an input, past every other queue's attempt limit", testNeverDropSurvivesFailures},
		{"an input outlives every retention", testNeverDropOutlivesRetention},
	}
}

// otherQueuesAttemptLimit is the most attempts any queue without NeverDrop
// declares: a NeverDrop task must survive more failures than that.
func otherQueuesAttemptLimit() int {
	limit := 0
	for _, d := range command.DefaultInventory() {
		if !d.Policy.NeverDrop {
			limit = max(limit, d.Policy.Attempts)
		}
	}
	return limit
}

func testNeverDropSurvivesFailures(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	b := open()
	bus := b.Transport()
	fails := otherQueuesAttemptLimit() + 2
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(fails)*scenarioTimeout)
	defer cancel()

	task, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-nd", "key-nd"))
	mustNoErr(t, err, "Submit")
	// The first failure is a code no other queue retries, to show the code
	// decides nothing here either.
	codes := []command.ErrorCode{command.CodeForbidden, command.CodeConflict}
	for attempt := 1; attempt <= fails; attempt++ {
		claimed, claimErr := bus.Claim(ctx, queue, "c1")
		mustNoErr(t, claimErr, fmt.Sprintf("Claim attempt %d", attempt))
		if claimed.UID != task.UID || claimed.Attempt < attempt {
			t.Fatalf("attempt %d claimed %s as attempt %d, want %s redelivered", attempt, claimed.UID, claimed.Attempt, task.UID)
		}
		mustNoErr(t, bus.Fail(ctx, claimed.UID, claimed.Lease.Token, codes[attempt%len(codes)], "keep failing"),
			fmt.Sprintf("Fail attempt %d", attempt))
		got, getErr := bus.GetTask(ctx, task.UID)
		mustNoErr(t, getErr, "GetTask")
		if got.State == command.StateDead {
			t.Fatalf("a NeverDrop task ended dead after %d failures", attempt)
		}
		b.Advance(d.Policy.Backoff.Max + 10*time.Millisecond)
	}

	dead, err := bus.DeadLetters(ctx, queue)
	mustNoErr(t, err, "DeadLetters")
	if len(dead) != 0 {
		t.Fatalf("DeadLetters = %+v, want none", dead)
	}
	stats, err := bus.Stats(ctx, queue, d.Kind)
	mustNoErr(t, err, "Stats")
	if stats.Pending != 1 || stats.Dead != 0 {
		t.Fatalf("Stats = %+v, want the input still pending after %d failures", stats, fails)
	}
	last, err := bus.Claim(ctx, queue, "c2")
	mustNoErr(t, err, "Claim after the failures")
	if last.UID != task.UID {
		t.Fatalf("claimed %s, want the input %s still waiting", last.UID, task.UID)
	}
	mustNoErr(t, bus.Settle(ctx, last.UID, last.Lease.Token), "Settle")
}

// retentionAge is far past every age limit any queue or bucket of the bus keeps:
// the dead-letter age, the records bucket's twice that, a delivery TTL.
const retentionAge = 60 * 24 * time.Hour

func testNeverDropOutlivesRetention(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	b := open()
	bus := b.Transport()

	task, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-ret", "key-ret"))
	mustNoErr(t, err, "Submit")
	b.Advance(retentionAge)

	got, err := bus.GetTask(ctx, task.UID)
	mustNoErr(t, err, "GetTask after every retention has passed")
	if got.State != command.StateQueued {
		t.Fatalf("state = %v, want the input still Queued", got.State)
	}
	claimed, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim after every retention has passed")
	if claimed.UID != task.UID {
		t.Fatalf("claimed %s, want the input %s still waiting", claimed.UID, task.UID)
	}
}

// testWaitingKeyListsOneKey pins the key-scoped waiting read: it lists one
// key's unsettled messages in submit order, the one held under a lease
// included, drops a settled one, never lists another key's, honours its limit
// and changes nothing (the message it listed is still claimable).
func testWaitingKeyListsOneKey(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	if d.Policy.DeliveryTTL > 0 {
		t.Skip("a hand-over queue is read through Peek")
	}
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Transport()
	kw, ok := bus.(command.KeyWaiter)
	if !ok {
		t.Skip("this backend has no key-scoped waiting read")
	}
	first, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-wk-1", "key-wk"))
	mustNoErr(t, err, msgSubmit1)
	second, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-wk-2", "key-wk"))
	mustNoErr(t, err, msgSubmit2)
	_, err = bus.Submit(ctx, req(queue, d.Kind, "cmd-wk-other", "key-wk-other"))
	mustNoErr(t, err, "Submit the other key's message")

	pair := keyPair{first: first, second: second}
	waitingKeyListing(ctx, t, kw, queue, pair)
	waitingKeyAcrossAClaim(ctx, t, bus, queue, pair)
}

// keyPair is the two messages of the one key the waiting-read scenario submits.
type keyPair struct{ first, second command.Task }

// waitingKeyListing checks the read lists one key's messages in submit order,
// honours the limit, and lists nothing for an empty key.
func waitingKeyListing(ctx context.Context, t *testing.T, kw command.KeyWaiter, queue command.Queue, pair keyPair) {
	t.Helper()
	first, second := pair.first, pair.second
	got, err := kw.WaitingKey(ctx, queue, "key-wk", 10)
	mustNoErr(t, err, "WaitingKey")
	if len(got) != 2 || got[0].UID != first.UID || got[1].UID != second.UID {
		t.Fatalf("WaitingKey = %+v, want the key's two messages in submit order", got)
	}
	if one, limitErr := kw.WaitingKey(ctx, queue, "key-wk", 1); limitErr != nil || len(one) != 1 || one[0].UID != first.UID {
		t.Fatalf("WaitingKey with limit 1 = %+v, %v, want the first message only", one, limitErr)
	}
	if none, noneErr := kw.WaitingKey(ctx, queue, "key-wk-never", 10); noneErr != nil || len(none) != 0 {
		t.Fatalf("WaitingKey of an empty key = %+v, %v, want nothing", none, noneErr)
	}
}

// waitingKeyAcrossAClaim checks the read leaves the order alone, lists a held
// message with its state, and drops a settled one.
func waitingKeyAcrossAClaim(ctx context.Context, t *testing.T, bus command.Transport, queue command.Queue, pair keyPair) {
	t.Helper()
	kw, ok := bus.(command.KeyWaiter)
	if !ok {
		t.Fatal("the backend lost its key-scoped waiting read")
	}
	first, second := pair.first, pair.second
	// Reading claimed nothing: the head is still the next claim, and once held
	// it is still listed, with its state.
	held, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim")
	if held.Key != "key-wk" || held.UID != first.UID {
		t.Fatalf("Claim = %+v, want the key's first message %s: the read must not have changed the order", held, first.UID)
	}
	got, err := kw.WaitingKey(ctx, queue, "key-wk", 10)
	mustNoErr(t, err, "WaitingKey while one is held")
	if len(got) != 2 || got[0].State != command.StateRunning {
		t.Fatalf("WaitingKey while one is held = %+v, want both, the first running", got)
	}

	mustNoErr(t, bus.Settle(ctx, held.UID, held.Lease.Token), "Settle")
	got, err = kw.WaitingKey(ctx, queue, "key-wk", 10)
	mustNoErr(t, err, "WaitingKey after the settle")
	if len(got) != 1 || got[0].UID != second.UID {
		t.Fatalf("WaitingKey after the settle = %+v, want only the second message", got)
	}
}
