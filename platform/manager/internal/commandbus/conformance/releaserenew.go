package conformance

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
)

// Scenarios of Release and Renew, the two optional interfaces the input
// consumer's endpoints stand on (design conversation-inputs-on-convoy-queues,
// D6/D12): a claim whose holder is gone goes back at once, and a claim whose
// holder is alive outlives one lease.

func releaser(t *testing.T, bus commandbus.Bus) commandbus.Releaser {
	t.Helper()
	r, ok := bus.(commandbus.Releaser)
	if !ok {
		t.Skip("this backend does not implement Releaser")
	}
	return r
}

func testReleaseMakesTheTaskClaimableAtOnce(t *testing.T, open func() Backing, d commandbus.Declaration, queue commandbus.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Bus()
	rel := releaser(t, bus)

	task, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-release", "key-release"))
	mustNoErr(t, err, "Submit")
	first, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim")
	mustNoErr(t, rel.Release(ctx, first.UID, first.Lease.Token, "holder gone"), "Release")

	// No Advance: a Release waits for no backoff.
	got, err := bus.Claim(ctx, queue, "c2")
	mustNoErr(t, err, "Claim after Release")
	if got.UID != task.UID || got.Attempt != 2 {
		t.Fatalf("claim after Release = %s attempt %d, want %s attempt 2 (the released attempt still counts)", got.UID, got.Attempt, task.UID)
	}
	if err := rel.Release(ctx, first.UID, first.Lease.Token, "again"); !errors.Is(err, commandbus.ErrLeaseLost) {
		t.Fatalf("Release with a spent token = %v, want ErrLeaseLost", err)
	}
}

func testReleaseOfTheLastAttemptGoesDead(t *testing.T, open func() Backing, d commandbus.Declaration, queue commandbus.Queue) {
	t.Helper()
	if d.Policy.Attempts <= 0 {
		t.Skip("queue declares unbounded attempts")
	}
	ctx, cancel := withTimeout()
	defer cancel()
	bus := open().Bus()
	rel := releaser(t, bus)

	task, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-release-dead", "key-release-dead"))
	mustNoErr(t, err, "Submit")
	for attempt := 1; attempt <= d.Policy.Attempts; attempt++ {
		claimed, claimErr := bus.Claim(ctx, queue, "c1")
		mustNoErr(t, claimErr, fmt.Sprintf("Claim attempt %d", attempt))
		mustNoErr(t, rel.Release(ctx, claimed.UID, claimed.Lease.Token, "holder gone"), fmt.Sprintf("Release attempt %d", attempt))
	}
	got, err := bus.GetTask(ctx, task.UID)
	mustNoErr(t, err, "GetTask")
	if got.State != commandbus.StateDead {
		t.Fatalf("state = %v after releasing all %d attempts, want Dead", got.State, d.Policy.Attempts)
	}
}

func testRenewKeepsTheLeaseBeyondOneLease(t *testing.T, open func() Backing, d commandbus.Declaration, queue commandbus.Queue) {
	t.Helper()
	ctx, cancel := withTimeout()
	defer cancel()
	b := open()
	bus := b.Bus()
	renewer, ok := bus.(commandbus.Renewer)
	if !ok {
		t.Skip("this backend does not implement Renewer")
	}

	_, err := bus.Submit(ctx, req(queue, d.Kind, "cmd-renew", "key-renew"))
	mustNoErr(t, err, "Submit")
	claimed, err := bus.Claim(ctx, queue, "c1")
	mustNoErr(t, err, "Claim")

	step := b.LeaseDuration() * 6 / 10
	for i := 0; i < 3; i++ {
		b.Advance(step)
		mustNoErr(t, renewer.Renew(ctx, claimed.UID, claimed.Lease.Token), fmt.Sprintf("Renew %d", i+1))
	}
	got, err := bus.GetTask(ctx, claimed.UID)
	mustNoErr(t, err, "GetTask")
	if got.State != commandbus.StateRunning || got.Lease == nil || got.Lease.Token != claimed.Lease.Token {
		t.Fatalf("after 1.8 leases of renewals the task is %+v, want the same lease still Running", got)
	}
	if err := renewer.Renew(ctx, claimed.UID, "not-the-token"); !errors.Is(err, commandbus.ErrLeaseLost) {
		t.Fatalf("Renew with a wrong token = %v, want ErrLeaseLost", err)
	}

	b.Advance(b.LeaseDuration() + time.Second)
	if err := renewer.Renew(ctx, claimed.UID, claimed.Lease.Token); !errors.Is(err, commandbus.ErrLeaseLost) {
		t.Fatalf("Renew after the lease lapsed = %v, want ErrLeaseLost", err)
	}
	reclaimCtx, reclaimCancel := context.WithTimeout(ctx, 2*time.Second)
	defer reclaimCancel()
	if _, err := bus.Claim(reclaimCtx, queue, "c2"); err != nil {
		t.Fatalf("a lapsed, unrenewed lease must be claimable again: %v", err)
	}
}
