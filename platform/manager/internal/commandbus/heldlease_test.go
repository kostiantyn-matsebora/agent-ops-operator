package commandbus_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
)

func TestHeldLeaseTokenResolvesOnlyALiveClaimOfTheNamedConsumer(t *testing.T) {
	ctx := context.Background()
	bus := memory.Open()
	const queue, key = commandbus.Queue("in.conversation"), commandbus.Key("conv-1")
	if _, err := bus.Submit(ctx, commandbus.SubmitRequest{Queue: queue, Key: key, CommandID: "c1", Payload: []byte("{}")}); err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	task, err := bus.(commandbus.KeyClaimer).ClaimKey(cctx, queue, key, "pod-a")
	if err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		claim   commandbus.HeldClaim
		want    string
		wantErr error
	}{
		"the holder with no recorded token": {claim: commandbus.HeldClaim{TaskUID: task.UID, Consumer: "pod-a"}, want: task.Lease.Token},
		"the holder with the current token": {claim: commandbus.HeldClaim{TaskUID: task.UID, Consumer: "pod-a", RecordedToken: task.Lease.Token}, want: task.Lease.Token},
		"another consumer":                  {claim: commandbus.HeldClaim{TaskUID: task.UID, Consumer: "pod-b"}, wantErr: commandbus.ErrLeaseLost},
		"a stale recorded token":            {claim: commandbus.HeldClaim{TaskUID: task.UID, Consumer: "pod-a", RecordedToken: "old"}, wantErr: commandbus.ErrLeaseLost},
		"a task the bus never issued":       {claim: commandbus.HeldClaim{TaskUID: "ffffffffffffffffffffffff", Consumer: "pod-a"}, wantErr: commandbus.ErrLeaseLost},
		"a record naming no task":           {claim: commandbus.HeldClaim{Consumer: "pod-a"}, wantErr: commandbus.ErrLeaseLost},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := commandbus.HeldLeaseToken(ctx, bus, tc.claim)
			if !errors.Is(err, tc.wantErr) || got != tc.want {
				t.Fatalf("HeldLeaseToken = %q, %v; want %q, %v", got, err, tc.want, tc.wantErr)
			}
		})
	}

	if err := bus.Settle(ctx, task.UID, task.Lease.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := commandbus.HeldLeaseToken(ctx, bus, commandbus.HeldClaim{TaskUID: task.UID, Consumer: "pod-a"}); !errors.Is(err, commandbus.ErrLeaseLost) {
		t.Fatalf("a settled claim resolved: %v, want ErrLeaseLost", err)
	}
}
