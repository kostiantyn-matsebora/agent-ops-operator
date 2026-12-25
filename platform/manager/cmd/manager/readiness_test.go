package main

import (
	"context"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"

	natsstate "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/nats"
)

func startTestNats(t *testing.T) *natsserver.Server {
	t.Helper()
	dir, err := os.MkdirTemp("", "agentops-nats-ready-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	srv, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dir,
		NoLog: true, NoSigs: true, DisableJetStreamBanner: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	t.Cleanup(srv.Shutdown)
	if !srv.ReadyForConnections(10 * time.Second) {
		t.Fatal("test nats-server never became ready")
	}
	return srv
}

// The readiness check reports not-ready while the one-time import has not
// completed, and while the server is unreachable.
func TestNatsReadinessCheckGatesOnTheImportAndTheServer(t *testing.T) {
	srv := startTestNats(t)
	conn, err := natsstate.Connect(natsstate.Config{URL: srv.ClientURL(), Replicas: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	backend, err := natsstate.OpenStores(context.Background(), conn, "agent-ops")
	if err != nil {
		t.Fatal(err)
	}

	check := natsReadinessCheck(conn, backend, elected())
	req := httptest.NewRequest("GET", "/readyz", nil)
	if err := check(req); err == nil {
		t.Fatal("want not-ready before the import has completed")
	}

	conn.Close()
	if err := check(req); err == nil {
		t.Fatal("want not-ready with the server unreachable")
	}
}

// elected is the channel a replica holding the Lease sees: already closed.
func elected() <-chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

// A replica that has not won the Lease is ready once the server is reachable,
// import or not. The import is the leader's, and the old replicas keep the
// Lease until a new one is ready, so waiting on it would stall an upgrade
// from kube forever.
func TestNatsReadinessCheckDoesNotWaitForTheImportOnAStandby(t *testing.T) {
	srv := startTestNats(t)
	conn, err := natsstate.Connect(natsstate.Config{URL: srv.ClientURL(), Replicas: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	backend, err := natsstate.OpenStores(context.Background(), conn, "agent-ops")
	if err != nil {
		t.Fatal(err)
	}
	standby := make(chan struct{})
	check := natsReadinessCheck(conn, backend, standby)
	req := httptest.NewRequest("GET", "/readyz", nil)
	if err := check(req); err != nil {
		t.Fatalf("a standby with a reachable server and no import: %v, want ready", err)
	}
	close(standby)
	if err := check(req); err == nil {
		t.Fatal("once elected, the replica must not be ready before the import has completed")
	}
	conn.Close()
	if err := natsReadinessCheck(conn, backend, make(chan struct{}))(req); err == nil {
		t.Fatal("a standby is not ready with the server unreachable")
	}
}
