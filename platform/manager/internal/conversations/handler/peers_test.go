package handler

import (
	"context"
	"testing"
	"time"

	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	runtimescontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/contract"
)

// A failed backoff read must not drop the wait to zero. A conversation whose
// starts are failing would hot-loop without a wait. The fallback floor holds.
func TestStartBackoffFallsBackWhenTheReadFails(t *testing.T) {
	p := Peers{Queries: query.NewProcessor()}
	got := p.StartBackoff(context.Background(), 3)
	if got == 0 {
		t.Fatal("StartBackoff returned zero on a failed read, so a failing conversation would hot-loop")
	}
	if got != startBackoffReadFallback {
		t.Fatalf("StartBackoff on a failed read = %v, want the fallback floor %v", got, startBackoffReadFallback)
	}
}

func TestStartBackoffReturnsTheReadWait(t *testing.T) {
	q := query.NewProcessor()
	if err := query.Register(q, func(runtimescontract.StartBackoff) (runtimescontract.StartBackoffWait, error) {
		return runtimescontract.StartBackoffWait{Wait: 2 * time.Minute}, nil
	}); err != nil {
		t.Fatal(err)
	}
	p := Peers{Queries: q}
	if got := p.StartBackoff(context.Background(), 3); got != 2*time.Minute {
		t.Fatalf("StartBackoff = %v, want the read wait 2m", got)
	}
}
