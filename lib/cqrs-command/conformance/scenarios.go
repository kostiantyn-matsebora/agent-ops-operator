package conformance

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

const (
	msgSubmit1       = "Submit 1"
	msgSubmit2       = "Submit 2"
	cmdPark          = "cmd-park"
	keyPark          = "key-park"
	fmtClaimedWanted = "claimed %s, want %s"
)

// withTimeout bounds one scenario's whole body — long enough for a slow CI
// runner, short enough that a genuine deadlock fails the test rather than
// hanging the suite.
func withTimeout() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), scenarioTimeout)
}

func req(queue command.Queue, kind command.Kind, cmdID command.CommandID, key command.Key) command.SubmitRequest {
	return command.SubmitRequest{Queue: queue, Kind: kind, CommandID: cmdID, Key: key, Payload: []byte("payload")}
}

func mustNoErr(t *testing.T, err error, what string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

// deadTask submits one task and drives it straight to Dead with a
// non-retryable code (design D-6), regardless of how many attempts the
// queue's policy allows — the shortest deterministic path to the state every
// park/release and dead-letter scenario needs.
func deadTask(ctx context.Context, t *testing.T, bus command.Transport, request command.SubmitRequest) command.Task {
	t.Helper()
	_, err := bus.Submit(ctx, request)
	mustNoErr(t, err, "Submit")
	claimed, err := bus.Claim(ctx, request.Queue, "dead-maker")
	mustNoErr(t, err, "Claim")
	mustNoErr(t, bus.Fail(ctx, claimed.UID, claimed.Lease.Token, command.CodeForbidden, "terminal by design"), "Fail")
	got, err := bus.GetTask(ctx, claimed.UID)
	mustNoErr(t, err, "GetTask")
	if got.State != command.StateDead {
		t.Fatalf("state = %v, want Dead", got.State)
	}
	return got
}

func testDurableAccept(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Transport()

	task, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-accept", "key-accept"))
	mustNoErr(t, err, "Submit")
	if task.State != command.StateQueued {
		t.Fatalf("state = %v, want Queued", task.State)
	}
	got, err := bus.GetTask(ctx, task.UID)
	mustNoErr(t, err, "GetTask")
	if got.UID != task.UID || got.Queue != queue || got.Kind != d.Kind {
		t.Fatalf("GetTask = %+v, want a durable copy of %+v", got, task)
	}
}

func testIdempotentSubmit(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Transport()
	request := req(queue, d.Kind, "cmd-idem", "key-idem")

	first, err := bus.Submit(ctx, request)
	mustNoErr(t, err, msgSubmit1)
	second, err := bus.Submit(ctx, request)
	mustNoErr(t, err, msgSubmit2)
	if second.UID != first.UID {
		t.Fatalf("a repeated CommandID minted a second task: %s != %s", second.UID, first.UID)
	}
}

// testDedupAcrossEveryState checks each named state of design D-4 one at a
// time, in its own Backing, rather than trying to walk one task through all
// of them — a task cannot be both Succeeded and Dead.
func testDedupAcrossEveryState(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	env := dedupEnv{open: open, d: d, queue: queue}

	cases := []struct {
		name string
		run  func(ctx context.Context, t *testing.T, e dedupEnv)
	}{
		{"queued", dedupQueued},
		{"running", dedupRunning},
		{"retrying", dedupRetrying},
		{"succeeded within window", dedupSucceededWithinWindow},
		{"succeeded past window", dedupSucceededPastWindow},
		{"dead", dedupDead},
		{"dead past cool-off", dedupDeadPastCoolOff},
		{"expired", dedupExpired},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.name == "retrying" && d.Policy.DeliveryTTL > 0 {
				t.Skip("a hand-over queue has no retrying state: a failure is final")
			}
			if c.name == "dead" && d.Policy.NeverDrop {
				t.Skip("a NeverDrop queue never ends a task dead")
			}
			c.run(ctx, t, env)
		})
	}
}

// dedupEnv is what each per-state dedup scenario shares.
type dedupEnv struct {
	open  func() Backing
	d     command.Declaration
	queue command.Queue
}

func dedupQueued(ctx context.Context, t *testing.T, e dedupEnv) {
	t.Helper()
	bus := e.open().Transport()
	request := req(e.queue, e.d.Kind, "cmd-q", "key-q")
	first, err := bus.Submit(ctx, request)
	mustNoErr(t, err, msgSubmit1)
	second, err := bus.Submit(ctx, request)
	mustNoErr(t, err, msgSubmit2)
	if second.UID != first.UID {
		t.Fatalf("a Queued task did not suppress a resubmit")
	}
}

func dedupRunning(ctx context.Context, t *testing.T, e dedupEnv) {
	t.Helper()
	bus := e.open().Transport()
	request := req(e.queue, e.d.Kind, "cmd-r", "key-r")
	first, err := bus.Submit(ctx, request)
	mustNoErr(t, err, "Submit")
	claimed, err := bus.Claim(ctx, e.queue, "c1")
	mustNoErr(t, err, "Claim")
	if claimed.UID != first.UID {
		t.Fatalf("claimed the wrong task")
	}
	second, err := bus.Submit(ctx, request)
	mustNoErr(t, err, "Submit while running")
	if second.UID != first.UID {
		t.Fatalf("a Running task did not suppress a resubmit")
	}
}

func dedupRetrying(ctx context.Context, t *testing.T, e dedupEnv) {
	t.Helper()
	bus := e.open().Transport()
	request := req(e.queue, e.d.Kind, "cmd-rt", "key-rt")
	first, err := bus.Submit(ctx, request)
	mustNoErr(t, err, "Submit")
	claimed, err := bus.Claim(ctx, e.queue, "c1")
	mustNoErr(t, err, "Claim")
	mustNoErr(t, bus.Fail(ctx, claimed.UID, claimed.Lease.Token, command.CodeConflict, "retry me"), "Fail")
	second, err := bus.Submit(ctx, request)
	mustNoErr(t, err, "Submit while retrying")
	if second.UID != first.UID {
		t.Fatalf("a Retrying task did not suppress a resubmit")
	}
}

func dedupSucceededWithinWindow(ctx context.Context, t *testing.T, e dedupEnv) {
	t.Helper()
	if e.d.Policy.DedupWindow <= 0 {
		t.Skip("queue declares no dedup window")
	}
	bus := e.open().Transport()
	request := req(e.queue, e.d.Kind, "cmd-s", "key-s")
	first, err := bus.Submit(ctx, request)
	mustNoErr(t, err, "Submit")
	claimed, err := bus.Claim(ctx, e.queue, "c1")
	mustNoErr(t, err, "Claim")
	mustNoErr(t, bus.Settle(ctx, claimed.UID, claimed.Lease.Token), "Settle")
	second, err := bus.Submit(ctx, request)
	mustNoErr(t, err, "Submit right after success")
	if second.UID != first.UID {
		t.Fatalf("a just-Succeeded task did not suppress a resubmit within its window")
	}
}

func dedupSucceededPastWindow(ctx context.Context, t *testing.T, e dedupEnv) {
	t.Helper()
	if e.d.Policy.DedupWindow <= 0 {
		t.Skip("queue declares no dedup window")
	}
	b := e.open()
	bus := b.Transport()
	request := req(e.queue, e.d.Kind, "cmd-sp", "key-sp")
	first, err := bus.Submit(ctx, request)
	mustNoErr(t, err, "Submit")
	claimed, err := bus.Claim(ctx, e.queue, "c1")
	mustNoErr(t, err, "Claim")
	mustNoErr(t, bus.Settle(ctx, claimed.UID, claimed.Lease.Token), "Settle")
	b.Advance(e.d.Policy.DedupWindow + time.Second)
	second, err := bus.Submit(ctx, request)
	mustNoErr(t, err, "Submit past the window")
	if second.UID == first.UID {
		t.Fatalf("a Succeeded task past its window still suppressed a resubmit")
	}
}

func dedupDead(ctx context.Context, t *testing.T, e dedupEnv) {
	t.Helper()
	bus := e.open().Transport()
	first := deadTask(ctx, t, bus, req(e.queue, e.d.Kind, "cmd-d", "key-d"))
	second, err := bus.Submit(ctx, req(e.queue, e.d.Kind, "cmd-d", "key-d"))
	mustNoErr(t, err, "Submit right after dead")
	switch {
	case e.d.Policy.ParkCoolOff > 0 && second.UID != first.UID:
		t.Fatalf("a just-Dead task did not suppress a resubmit during its park cool-off")
	case e.d.Policy.ParkCoolOff <= 0 && second.UID == first.UID:
		t.Fatalf("a Dead task with no park cool-off (D-5: never parked) still suppressed an immediate resubmit")
	}
}

func dedupDeadPastCoolOff(ctx context.Context, t *testing.T, e dedupEnv) {
	t.Helper()
	if e.d.Policy.ParkCoolOff <= 0 {
		t.Skip("queue never parks (D-5)")
	}
	b := e.open()
	bus := b.Transport()
	first := deadTask(ctx, t, bus, req(e.queue, e.d.Kind, "cmd-dp", "key-dp"))
	b.Advance(e.d.Policy.ParkCoolOff + time.Second)
	second, err := bus.Submit(ctx, req(e.queue, e.d.Kind, "cmd-dp", "key-dp"))
	mustNoErr(t, err, "Submit past the cool-off")
	if second.UID == first.UID {
		t.Fatalf("a Dead task past its cool-off still suppressed a resubmit")
	}
}

func dedupExpired(ctx context.Context, t *testing.T, e dedupEnv) {
	t.Helper()
	if e.d.Policy.TTL <= 0 {
		t.Skip("queue declares no TTL")
	}
	b := e.open()
	bus := b.Transport()
	request := req(e.queue, e.d.Kind, "cmd-e", "key-e")
	first, err := bus.Submit(ctx, request)
	mustNoErr(t, err, "Submit")
	b.Advance(e.d.Policy.TTL + time.Second)
	got, err := bus.GetTask(ctx, first.UID)
	mustNoErr(t, err, "GetTask")
	if got.State != command.StateExpired {
		t.Fatalf("state = %v, want Expired", got.State)
	}
	second, err := bus.Submit(ctx, request)
	mustNoErr(t, err, "Submit after expiry")
	if second.UID == first.UID {
		t.Fatalf("an Expired task still suppressed a resubmit")
	}
}

func testParkThenRelease(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	b := open()
	bus := b.Transport()

	first := deadTask(ctx, t, bus, req(queue, d.Kind, cmdPark, keyPark))

	suppressed, err := bus.Submit(ctx, req(queue, d.Kind, cmdPark, keyPark))
	mustNoErr(t, err, "Submit immediately after dead")
	if d.Policy.ParkCoolOff > 0 && suppressed.UID != first.UID {
		t.Fatalf("a parked id was not suppressed immediately after going dead")
	}

	b.Advance(d.Policy.ParkCoolOff + time.Second)
	released, err := bus.Submit(ctx, req(queue, d.Kind, cmdPark, keyPark))
	mustNoErr(t, err, "Submit after the cool-off")
	if released.UID == first.UID {
		t.Fatalf("the id was not released once its park cool-off elapsed")
	}
	if _, err := bus.GetTask(ctx, first.UID); err != nil {
		t.Fatalf("the original dead task's record should still read back: %v", err)
	}
}

func testFIFOWithRetryKeepingPlace(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	b := open()
	bus := b.Transport()

	a, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-a", "key-a"))
	mustNoErr(t, err, "Submit A")
	claimedA, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim A")
	if claimedA.UID != a.UID {
		t.Fatalf("claimed %s, want A (%s)", claimedA.UID, a.UID)
	}
	mustNoErr(t, bus.Fail(ctx, claimedA.UID, claimedA.Lease.Token, command.CodeConflict, "retry"), "Fail A")

	bTask, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-b", "key-b"))
	mustNoErr(t, err, "Submit B")
	claimed, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim (expect B, A still backing off)")
	if claimed.UID != bTask.UID {
		t.Fatalf("claimed %s while A is retrying, want B (%s)", claimed.UID, bTask.UID)
	}
	mustNoErr(t, bus.Settle(ctx, claimed.UID, claimed.Lease.Token), "Settle B")

	// A's backoff elapses, and a brand-new C arrives after it — A must
	// still come first: its Order was assigned before C's, and a retry
	// never moves a task to the back of the queue.
	b.Advance(d.Policy.Backoff.Max + time.Second)
	cTask, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-c", "key-c"))
	mustNoErr(t, err, "Submit C")
	claimed, err = bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim (expect A back)")
	if claimed.UID != a.UID {
		t.Fatalf("claimed %s, want A (%s) to keep its place ahead of C (%s)", claimed.UID, a.UID, cTask.UID)
	}
}

func testSerializationPerKeyUnderParallelConsumers(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Transport()

	first, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-serial-1", "key-serial"))
	mustNoErr(t, err, msgSubmit1)
	second, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-serial-2", "key-serial"))
	mustNoErr(t, err, msgSubmit2)

	claimed, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim first")
	if claimed.UID != first.UID {
		t.Fatalf("claimed %s first, want %s", claimed.UID, first.UID)
	}

	// Several consumers race the same queue while the key's first task is
	// still Running. None may be handed the second.
	const consumers = 8
	results := make(chan command.Task, consumers)
	raceCtx, raceCancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer raceCancel()
	var wg sync.WaitGroup
	for i := 0; i < consumers; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if task, claimErr := bus.Claim(raceCtx, queue, fmt.Sprintf("racer-%d", n)); claimErr == nil {
				results <- task
			}
		}(i)
	}
	wg.Wait()
	close(results)
	for got := range results {
		if got.UID == second.UID {
			t.Fatalf("the second task of a shared key was claimed while the first was still running")
		}
	}

	mustNoErr(t, bus.Settle(ctx, claimed.UID, claimed.Lease.Token), "Settle first")
	freed, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim after settling the first")
	if freed.UID != second.UID {
		t.Fatalf("claimed %s after settling the first, want %s", freed.UID, second.UID)
	}
}

func testLeaseCompletionThroughASecondHandle(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	b := open()
	first, second := b.Transport(), b.Transport()

	task, err := first.Submit(ctx, req(queue, d.Kind, "cmd-handle", "key-handle"))
	mustNoErr(t, err, "Submit")
	claimed, err := first.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim")
	if claimed.UID != task.UID {
		t.Fatalf("claimed the wrong task")
	}

	if err := second.Settle(ctx, claimed.UID, claimed.Lease.Token); err != nil {
		t.Fatalf("Settle through a second handle on the same store: %v", err)
	}
	// A consumed task is removed from the log: absent through every handle.
	if _, err := first.GetTask(ctx, claimed.UID); !errors.Is(err, command.ErrNotFound) {
		t.Fatalf("GetTask of a consumed task = %v, want ErrNotFound", err)
	}
}

// testRunningListsHeldLeases pins Running: a claimed task is listed, with
// its lease token, through a handle that did not claim it (the resume case:
// the reconnect lands on another replica); a settled one is not; a lapsed
// lease is not.
func testRunningListsHeldLeases(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	b := open()
	if d.Policy.TTL > 0 && d.Policy.TTL <= leaseOf(b, d) {
		t.Skip("queue's TTL does not outlive a lapsed lease")
	}
	ctx, cancel := withTimeout()
	defer cancel()
	first, second := b.Transport(), b.Transport()

	a, err := first.Submit(ctx, req(queue, d.Kind, "cmd-run-a", "key-run-a"))
	mustNoErr(t, err, "Submit a")
	_, err = first.Submit(ctx, req(queue, d.Kind, "cmd-run-b", "key-run-b"))
	mustNoErr(t, err, "Submit b")
	queues := []command.Queue{queue}
	assertRunningNone(ctx, t, second, queues, "Running before any claim")
	claimedA, err := first.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim a")
	claimedB, err := first.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim b")

	assertRunningBothClaimed(ctx, t, second, queue, [3]command.Task{a, claimedA, claimedB})

	mustNoErr(t, second.Settle(ctx, claimedA.UID, claimedA.Lease.Token), "Settle a")
	got, err := first.Running(ctx, queues, "")
	mustNoErr(t, err, "Running after settle")
	if len(got) != 1 || got[0].UID != claimedB.UID {
		t.Fatalf("Running after settling a = %+v, want only b", got)
	}

	b.Advance(leaseOf(b, d) + time.Second)
	got, err = first.Running(ctx, queues, "")
	mustNoErr(t, err, "Running after lapse")
	if len(got) != 0 {
		t.Fatalf("Running listed a lapsed lease: %+v", got)
	}
}

// assertRunningNone fails unless Running over queues answers cleanly with nothing.
func assertRunningNone(ctx context.Context, t *testing.T, tr command.Transport, queues []command.Queue, what string) {
	t.Helper()
	got, err := tr.Running(ctx, queues, "")
	if err != nil || len(got) != 0 {
		t.Fatalf("%s = %v, %v; want none", what, got, err)
	}
}

// assertRunningBothClaimed pins (tasks: the submitted a, its claim, and the claim of b) that a handle which did not claim lists both
// held tasks in log order, carries the live lease token, and lists nothing
// of another queue.
func assertRunningBothClaimed(ctx context.Context, t *testing.T, tr command.Transport, queue command.Queue, tasks [3]command.Task) {
	t.Helper()
	a, claimedA, claimedB := tasks[0], tasks[1], tasks[2]
	got, err := tr.Running(ctx, []command.Queue{queue}, "")
	mustNoErr(t, err, "Running")
	if len(got) != 2 || got[0].UID != a.UID || got[1].UID != claimedB.UID {
		t.Fatalf("Running = %+v, want both claimed tasks in log order", got)
	}
	if got[0].Lease == nil || got[0].Lease.Token != claimedA.Lease.Token {
		t.Fatalf("Running must carry the live lease token so another replica can settle it")
	}
	if other, _ := tr.Running(ctx, []command.Queue{queue + "-other"}, ""); len(other) != 0 {
		t.Fatalf("Running listed another queue's tasks: %v", other)
	}
}

func testLeaseLapseRedelivery(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	b := open()
	lease := leaseOf(b, d)
	if d.Policy.TTL > 0 && d.Policy.TTL <= lease {
		// A lapse this long also outlives the queue's own TTL, counted from
		// the ORIGINAL SubmittedAt. Redelivery cannot be the right outcome
		// there — see testLeaseLapseExpiresUnderAShortTTL, which covers
		// exactly this queue instead.
		t.Skip("queue's TTL does not outlive a lapsed lease; see testLeaseLapseExpiresUnderAShortTTL")
	}
	ctx, cancel := withTimeout()
	defer cancel()
	bus := b.Transport()

	task, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-lapse", "key-lapse"))
	mustNoErr(t, err, "Submit")
	claimed, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim")
	if claimed.Attempt != 1 {
		t.Fatalf("Attempt = %d, want 1", claimed.Attempt)
	}

	b.Advance(lease + time.Second)
	redelivered, err := bus.Claim(ctx, queue, "c2")
	mustNoErr(t, err, "Claim after lapse")
	if redelivered.UID != task.UID {
		t.Fatalf("claimed %s, want the lapsed task %s redelivered", redelivered.UID, task.UID)
	}
	if redelivered.Attempt != 2 {
		t.Fatalf("Attempt = %d, want 2 (the lapse counted as a failed attempt)", redelivered.Attempt)
	}
	if redelivered.Code != command.CodeUnavailable {
		t.Fatalf("Code = %q, want %q", redelivered.Code, command.CodeUnavailable)
	}
	if err := bus.Settle(ctx, claimed.UID, claimed.Lease.Token); err == nil {
		t.Fatalf("Settle through the lapsed lease unexpectedly succeeded")
	}
}

// testLeaseLapseExpiresUnderAShortTTL covers the queues
// testLeaseLapseRedelivery skips: a lease long enough to outlive the
// queue's own TTL means a lapsed, retried task is immediately past its
// TTL (counted from its original SubmittedAt, design D-4) and expires
// rather than coming back for redelivery. A restart must not deliver a
// notice this stale — the exact reason D-5 gives ephemeral sends a TTL.
func testLeaseLapseExpiresUnderAShortTTL(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	b := open()
	lease := leaseOf(b, d)
	if d.Policy.TTL <= 0 || d.Policy.TTL > lease {
		t.Skip("queue's TTL outlives the bus's lease; see testLeaseLapseRedelivery")
	}
	ctx, cancel := withTimeout()
	defer cancel()
	bus := b.Transport()

	task, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-lapse-ttl", "key-lapse-ttl"))
	mustNoErr(t, err, "Submit")
	claimed, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim")
	if claimed.UID != task.UID {
		t.Fatalf(fmtClaimedWanted, claimed.UID, task.UID)
	}

	b.Advance(lease + time.Second)
	got, err := bus.GetTask(ctx, task.UID)
	mustNoErr(t, err, "GetTask")
	if got.State != command.StateExpired {
		t.Fatalf("state = %v, want Expired (a lapse this long also outlives the queue's TTL)", got.State)
	}

	// A fresh arrival sharing the same key, submitted only now, must not be
	// blocked by the one that just expired.
	next, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-lapse-ttl-2", "key-lapse-ttl"))
	mustNoErr(t, err, "Submit (same key, after the expiry)")
	freed, err := bus.Claim(ctx, queue, "c2")
	mustNoErr(t, err, "Claim")
	if freed.UID != next.UID {
		t.Fatalf(fmtClaimedWanted, freed.UID, next.UID)
	}
}

func testBoundedRetryIntoDead(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	b := open()
	bus := b.Transport()

	task, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-bounded", "key-bounded"))
	mustNoErr(t, err, "Submit")

	for attempt := 1; attempt <= d.Policy.Attempts; attempt++ {
		claimed, claimErr := bus.Claim(ctx, queue, "c1")
		mustNoErr(t, claimErr, fmt.Sprintf("Claim attempt %d", attempt))
		if claimed.UID != task.UID {
			t.Fatalf(fmtClaimedWanted, claimed.UID, task.UID)
		}
		if claimed.Attempt != attempt {
			t.Fatalf("Attempt = %d, want %d", claimed.Attempt, attempt)
		}
		mustNoErr(t, bus.Fail(ctx, claimed.UID, claimed.Lease.Token, command.CodeConflict, "keep failing"),
			fmt.Sprintf("Fail attempt %d", attempt))
		if attempt < d.Policy.Attempts {
			b.Advance(d.Policy.Backoff.Max + time.Second)
		}
	}

	got, err := bus.GetTask(ctx, task.UID)
	mustNoErr(t, err, "GetTask")
	if got.State != command.StateDead {
		t.Fatalf("state = %v, want Dead after exhausting %d attempts", got.State, d.Policy.Attempts)
	}

	emptyCtx, emptyCancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer emptyCancel()
	if _, err := bus.Claim(emptyCtx, queue, "c1"); err == nil {
		t.Fatalf("Claim returned a task after the only one went Dead")
	}
}

func testTTLExpiryCountsAsSettled(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	if d.Policy.TTL <= 0 {
		t.Skip("queue declares no TTL")
	}
	ctx, cancel := withTimeout()
	defer cancel()
	b := open()
	bus := b.Transport()

	first, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-ttl-1", "key-ttl"))
	mustNoErr(t, err, "Submit first")

	b.Advance(d.Policy.TTL + time.Second)

	got, err := bus.GetTask(ctx, first.UID)
	mustNoErr(t, err, "GetTask")
	if got.State != command.StateExpired {
		t.Fatalf("state = %v, want Expired", got.State)
	}

	// Submitted only now, sharing first's key: a second task minted BEFORE
	// the advance would itself have aged past the same TTL, so this is the
	// one way to test "an Expired task must not block its key" without
	// the fresh arrival expiring right along with it.
	second, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-ttl-2", "key-ttl"))
	mustNoErr(t, err, "Submit second (same key, after the expiry)")

	// The expired task must not block the second, even though it was
	// never claimed and never explicitly settled (design D-4: "expired
	// counts as settled for ordering").
	claimed, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim")
	if claimed.UID != second.UID {
		t.Fatalf("claimed %s, want %s — an Expired task must release its key", claimed.UID, second.UID)
	}
}

func testDeadLetterListing(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Transport()

	// deadTask's own Claim takes the oldest eligible task in the queue, so
	// it must run before anything else is queued, or it claims that other
	// task instead of its own.
	dead := deadTask(ctx, t, bus, req(queue, d.Kind, "cmd-dl-dead", "key-dl-dead"))
	alive, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-dl-alive", "key-dl-alive"))
	mustNoErr(t, err, "Submit alive")

	byQueue, err := bus.DeadLetters(ctx, queue)
	mustNoErr(t, err, "DeadLetters(queue)")
	if !containsUID(byQueue, dead.UID) {
		t.Fatalf("DeadLetters(%q) missing %s", queue, dead.UID)
	}
	if containsUID(byQueue, alive.UID) {
		t.Fatalf("DeadLetters(%q) listed a task that is not dead", queue)
	}

	all, err := bus.DeadLetters(ctx, "")
	mustNoErr(t, err, `DeadLetters("")`)
	if !containsUID(all, dead.UID) {
		t.Fatalf(`DeadLetters("") missing %s`, dead.UID)
	}
}

// leaseOf is how long a claim on d's queue runs before it lapses: the queue's
// own ack wait when it declares one, else the backing's bus-wide lease.
func leaseOf(b Backing, d command.Declaration) time.Duration {
	if d.Policy.AckWait > 0 {
		return d.Policy.AckWait
	}
	return b.LeaseDuration()
}

func containsUID(tasks []command.Task, uid string) bool {
	for i := range tasks {
		if tasks[i].UID == uid {
			return true
		}
	}
	return false
}

func testPerQueueStatistics(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Transport()

	// A NeverDrop queue never ends a task dead, so it has no dead count to read.
	wantDead := 0
	if !d.Policy.NeverDrop {
		deadTask(ctx, t, bus, req(queue, d.Kind, "cmd-stat-dead", "key-stat-dead"))
		wantDead = 1
	}

	running, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-stat-running", "key-stat-running"))
	mustNoErr(t, err, "Submit running")
	claimedRunning, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim running")
	if claimedRunning.UID != running.UID {
		t.Fatalf(fmtClaimedWanted, claimedRunning.UID, running.UID)
	}

	pending, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-stat-pending", "key-stat-pending"))
	mustNoErr(t, err, "Submit pending")

	stats, err := bus.Stats(ctx, queue, d.Kind)
	mustNoErr(t, err, "Stats")
	if stats.Queue != queue || stats.Kind != d.Kind {
		t.Fatalf("Stats identifies %q/%q, want %q/%q", stats.Queue, stats.Kind, queue, d.Kind)
	}
	assertStatCounts(t, stats, pending, wantDead)
	assertStatIdentities(t, stats, pending, running)
}

func assertStatCounts(t *testing.T, stats command.QueueStats, pending command.Task, wantDead int) {
	t.Helper()
	if stats.Running != 1 {
		t.Fatalf("Running = %d, want 1", stats.Running)
	}
	if stats.Pending < 1 {
		t.Fatalf("Pending = %d, want at least 1 (%s still queued)", stats.Pending, pending.UID)
	}
	if stats.Dead != wantDead {
		t.Fatalf("Dead = %d, want %d", stats.Dead, wantDead)
	}
}

// assertStatIdentities pins the ages and the identities OpQueue.Stats()
// needs beside the counts (async-command-bus task 6): an op id (CommandID)
// and an ordering key alone cannot be recovered from a count.
func assertStatIdentities(t *testing.T, stats command.QueueStats, pending, running command.Task) {
	t.Helper()
	if stats.OldestPendingAge <= 0 {
		t.Fatalf("OldestPendingAge = %v, want > 0", stats.OldestPendingAge)
	}
	if stats.OldestPendingID != pending.CommandID || stats.OldestPendingKey != pending.Key {
		t.Fatalf("OldestPendingID/Key = %q/%q, want %q/%q",
			stats.OldestPendingID, stats.OldestPendingKey, pending.CommandID, pending.Key)
	}
	if stats.OldestRunningAge <= 0 {
		t.Fatalf("OldestRunningAge = %v, want > 0", stats.OldestRunningAge)
	}
	if stats.OldestRunningID != running.CommandID || stats.OldestRunningKey != running.Key {
		t.Fatalf("OldestRunningID/Key = %q/%q, want %q/%q",
			stats.OldestRunningID, stats.OldestRunningKey, running.CommandID, running.Key)
	}
}

// testPerInvocationInFlightCap is not one of design D-14/2.6's named
// scenarios — those are silent on the in-flight cap — but D-5 declares it
// as part of every queue's policy, and test-coverage.md owes it the same
// coverage as any other declared behaviour. Skipped on a queue whose
// policy declares no cap (every one except "conv" today).
func testPerInvocationInFlightCap(t *testing.T, open func() Backing, d command.Declaration, queue command.Queue) {
	t.Helper()
	if _, ok := open().(CapBacking); !ok {
		t.Skip("this backend does not enforce a per-invocation in-flight cap")
	}
	invCap := d.Policy.InFlightCapPerInvocation
	if invCap <= 0 {
		t.Skip("queue declares no per-invocation in-flight cap")
	}
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Transport()

	for i := 0; i < invCap+1; i++ {
		_, err := bus.Submit(ctx, command.SubmitRequest{
			Queue: queue, Kind: d.Kind,
			CommandID:    command.CommandID(fmt.Sprintf("cmd-cap-%d", i)),
			Key:          command.Key(fmt.Sprintf("key-cap-%d", i)),
			InvocationID: "invocation-cap",
		})
		mustNoErr(t, err, "Submit")
	}

	var claimed []command.Task
	for i := 0; i < invCap; i++ {
		task, err := bus.Claim(ctx, queue, fmt.Sprintf("c%d", i))
		mustNoErr(t, err, "Claim")
		claimed = append(claimed, task)
	}

	overCapCtx, overCapCancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer overCapCancel()
	if _, err := bus.Claim(overCapCtx, queue, "over-cap"); err == nil {
		t.Fatalf("claimed a task past the invocation's in-flight cap of %d", invCap)
	}

	mustNoErr(t, bus.Settle(ctx, claimed[0].UID, claimed[0].Lease.Token), "Settle")
	if _, err := bus.Claim(ctx, queue, "after-settle"); err != nil {
		t.Fatalf("Claim after settling freed a cap slot: %v", err)
	}
}

func testGapFreeResumableFeed(t *testing.T, open func() Backing) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Transport()
	const queue, kind = command.Queue("conv"), command.KindDefault

	for i := 0; i < 3; i++ {
		_, err := bus.Submit(ctx, req(queue, kind,
			command.CommandID(fmt.Sprintf("cmd-feed-%d", i)), command.Key(fmt.Sprintf("key-feed-%d", i))))
		mustNoErr(t, err, "Submit")
	}

	// resume 0 means "from now" (mirroring internal/state.Watch), so the
	// three submits above are deliberately NOT what this feed observes —
	// only the claim and settle that follow are.
	events, err := bus.Feed(ctx, 0)
	mustNoErr(t, err, "Feed")

	claimed, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim")
	mustNoErr(t, bus.Settle(ctx, claimed.UID, claimed.Lease.Token), "Settle")

	got := collectEvents(t, events, 2)
	assertGapFreeClaimSettle(t, got, claimed)

	resumed, err := bus.Feed(ctx, got[0].Sequence)
	mustNoErr(t, err, "Feed resumed")
	select {
	case ev := <-resumed:
		if ev.Sequence != got[1].Sequence {
			t.Fatalf("resumed feed's first event has sequence %d, want %d (strictly after %d)",
				ev.Sequence, got[1].Sequence, got[0].Sequence)
		}
	case <-time.After(scenarioTimeout):
		t.Fatalf("resumed feed delivered nothing")
	}
}

// collectEvents reads want events from a feed, failing at scenarioTimeout.
func collectEvents(t *testing.T, events <-chan command.TaskEvent, want int) []command.TaskEvent {
	t.Helper()
	var got []command.TaskEvent
	for len(got) < want {
		select {
		case ev := <-events:
			got = append(got, ev)
		case <-time.After(scenarioTimeout):
			t.Fatalf("feed delivered %d events, want at least %d (claim, settle)", len(got), want)
		}
	}
	return got
}

// assertGapFreeClaimSettle pins consecutive sequences and the claim-then-settle states.
func assertGapFreeClaimSettle(t *testing.T, got []command.TaskEvent, claimed command.Task) {
	t.Helper()
	var last command.Sequence
	for i := range got {
		if last != 0 && got[i].Sequence != last+1 {
			t.Fatalf("feed sequence jumped from %d to %d", last, got[i].Sequence)
		}
		last = got[i].Sequence
	}
	if got[0].UID != claimed.UID || got[0].State != command.StateRunning {
		t.Fatalf("first event = %+v, want the claim (Running) on %s", got[0], claimed.UID)
	}
	if got[1].State != command.StateSucceeded {
		t.Fatalf("second event state = %v, want Succeeded", got[1].State)
	}
}
