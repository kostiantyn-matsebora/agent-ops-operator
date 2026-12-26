package nats

import (
	"context"
	"strings"
	"testing"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

// The Option constructors are the public knob a caller turns to depart from
// the bus's defaults (design: "a new message type is one more answer here,
// and no other change" for WithRouting). Each is asserted by its effect on
// the config newBusConfig builds, not by its one-line body.
func TestOptionsOverrideTheBusConfigDefaults(t *testing.T) {
	routing := func(string) Mode { return ModeRegular }
	cfg := newBusConfig([]Option{
		WithReplicas(3),
		WithDeadLetterRetention(time.Hour, 7),
		WithRouting(routing),
		WithConsumerConcurrency(9),
	})
	if cfg.replicas != 3 {
		t.Fatalf("replicas = %d, want 3", cfg.replicas)
	}
	if cfg.deadLetterMaxAge != time.Hour || cfg.deadLetterMaxCount != 7 {
		t.Fatalf("dead letter retention = (%s, %d), want (1h, 7)", cfg.deadLetterMaxAge, cfg.deadLetterMaxCount)
	}
	if cfg.routing("anything") != ModeRegular {
		t.Fatal("WithRouting did not take effect")
	}
	if cfg.concurrency != 9 {
		t.Fatalf("concurrency = %d, want 9", cfg.concurrency)
	}
}

// Reachable is what a production readiness probe calls (design D-13): it must
// answer nil against a live server and a wrapped error once the connection is
// gone, never leaving a caller to guess from a bare client error.
func TestReachableReportsTheServerIsUpThenDownOnceClosed(t *testing.T) {
	srv, err := newTestServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	conn, err := Connect(Config{URL: srv.ClientURL(), Replicas: 1})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.Reachable(ctx); err != nil {
		t.Fatalf("a live server reported unreachable: %v", err)
	}
	conn.Close()
	if err := conn.Reachable(ctx); err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("Reachable after Close = %v, want an error naming it unreachable", err)
	}
}

// Publisher.Close is the Watermill Publisher contract's close method: the
// broker owns durability, so it has nothing of its own to release.
func TestPublisherCloseIsANoOp(t *testing.T) {
	pub := newPublisher(pubsubConfig{})
	if err := pub.Close(); err != nil {
		t.Fatalf("Publisher.Close() = %v, want nil", err)
	}
}

// OpenWhenReady is the forming-cluster retry Open itself does not do (task 8):
// it returns the bus the moment Open succeeds, without waiting out any more
// of its budget.
func TestOpenWhenReadySucceedsAtOnceAgainstALiveServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	b, err := OpenWhenReady(ctx, testConn, newScope(t), 5*time.Second, 10*time.Millisecond, 2*time.Second,
		WithInventory(fastInventory()), WithLeaseDuration(testLease))
	if err != nil {
		t.Fatalf("OpenWhenReady: %v", err)
	}
	t.Cleanup(b.Close)
}

// OpenWhenReady with no overall timeout (zero means wait without a deadline)
// still returns as soon as Open succeeds — the zero-timeout branch of
// waitContext is exercised by this call alone.
func TestOpenWhenReadyWithNoOverallTimeoutStillReturnsOnSuccess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	b, err := OpenWhenReady(ctx, testConn, newScope(t), 0, 10*time.Millisecond, 2*time.Second,
		WithInventory(fastInventory()), WithLeaseDuration(testLease))
	if err != nil {
		t.Fatalf("OpenWhenReady: %v", err)
	}
	t.Cleanup(b.Close)
}

// OpenWhenReady gives up once its own wait elapses, naming the last attempt's
// error rather than swallowing it — a caller sees why opening never
// succeeded, not just that it timed out.
func TestOpenWhenReadyGivesUpAfterTheWaitAndNamesTheLastError(t *testing.T) {
	srv, err := newTestServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	conn, err := Connect(Config{URL: srv.ClientURL(), Replicas: 1})
	if err != nil {
		t.Fatal(err)
	}
	conn.nc.Close() // every subsequent Open attempt now fails
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = OpenWhenReady(ctx, conn, newScope(t), 300*time.Millisecond, 50*time.Millisecond, 100*time.Millisecond)
	if err == nil {
		t.Fatal("want an error, got none")
	}
	if !strings.Contains(err.Error(), "last attempt") {
		t.Fatalf("error %q does not name the last attempt", err)
	}
}

// Run is the sweep loop OpenFromEnv's Setup.Sweep hands the application
// (design: "it runs on EVERY replica, never only the leader"). It must sweep
// at least once and then stop the instant its context ends, rather than
// block on its own ticker.
func TestRunSweepsThenStopsWhenItsContextEnds(t *testing.T) {
	b := openBus(t, newScope(t), WithSweepInterval(time.Hour))
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() { b.Run(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return once its context ended")
	}
}

// Run also stops once the bus itself is closed, independent of the context it
// was called with — a sweep loop must never outlive the transport.
func TestRunStopsOnceTheBusIsClosed(t *testing.T) {
	b := openBus(t, newScope(t), WithSweepInterval(time.Hour))
	done := make(chan struct{})
	go func() { b.Run(context.Background()); close(done) }()
	time.Sleep(50 * time.Millisecond) // let it sweep at least once
	b.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return once the bus closed")
	}
}

// A lapsed lease on a hand-over queue (a DeliveryTTL) is a final failure even
// when the queue is also NeverDrop, matching entrylog.Retries: the adapter owns
// retry there (design D-17). A NeverDrop queue with no DeliveryTTL still retries.
func TestALapsedLeaseOnAHandOverQueueIsFinalEvenWhenNeverDrop(t *testing.T) {
	now := time.Now()
	b := &Transport{cfg: busConfig{inventory: []command.Declaration{
		{Queue: "handover", Policy: command.Policy{NeverDrop: true, DeliveryTTL: time.Minute}},
		{Queue: "durable", Policy: command.Policy{NeverDrop: true}},
	}}}
	lapsed := func(q command.Queue) command.Task {
		return command.Task{Queue: q, State: command.StateRunning, Attempt: 9, MaxAttempts: 1,
			Lease: &command.Lease{Until: now.Add(-time.Second)}}
	}
	if got := b.viewOf(lapsed("handover"), now).State; got != command.StateDead {
		t.Fatalf("hand-over lapse state = %s, want dead", got)
	}
	if got := b.viewOf(lapsed("durable"), now).State; got != command.StateRetrying {
		t.Fatalf("NeverDrop lapse state = %s, want retrying", got)
	}
}
