package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	commandnats "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command-nats"
)

func TestManagerReplicasDefaultsToOne(t *testing.T) {
	for _, tc := range []struct{ name, val string }{
		{"unset", ""},
		{"unparseable", "many"},
		{"zero", "0"},
		{"negative", "-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(managerReplicasEnv, tc.val)
			if got := managerReplicas(); got != 1 {
				t.Fatalf("managerReplicas() = %d, want 1", got)
			}
		})
	}
}

func TestManagerReplicasReadsAnExplicitCount(t *testing.T) {
	t.Setenv(managerReplicasEnv, "3")
	if got := managerReplicas(); got != 3 {
		t.Fatalf("managerReplicas() = %d, want 3", got)
	}
}

func TestNewCommandTransportOpensMemory(t *testing.T) {
	t.Setenv(commandnats.EnvBackend, commandnats.BackendMemory)
	bus, err := newCommandTransport(testManager(t), "agent-ops")
	if err != nil || bus == nil {
		t.Fatalf("got (%v, %v), want a bus and no error", bus, err)
	}
}

func TestNewCommandTransportRefusesAnUnknownBackend(t *testing.T) {
	t.Setenv(commandnats.EnvBackend, "nosuch")
	if _, err := newCommandTransport(testManager(t), "agent-ops"); err == nil || !strings.Contains(err.Error(), `"nosuch"`) {
		t.Fatalf("got %v, want an error naming nosuch", err)
	}
}

func TestNewCommandTransportNeverReadsTheStateStoresNatsVariables(t *testing.T) {
	t.Setenv(commandnats.EnvBackend, commandnats.BackendNats)
	t.Setenv("NATS_URL", "nats://127.0.0.1:1")
	t.Setenv(commandnats.EnvURL, "")
	if _, err := newCommandTransport(testManager(t), "agent-ops"); err == nil || !strings.Contains(err.Error(), commandnats.EnvURL) {
		t.Fatalf("newCommandTransport = %v, want a failure naming %s, not NATS_URL", err, commandnats.EnvURL)
	}
}

// withSingleNodeReplicas narrows every Open call this test makes to one
// replica — the embedded, single-process nats-server startTestNats starts
// refuses the backend's own 3-replica production default outright.
func withSingleNodeReplicas(t *testing.T) {
	t.Helper()
	old := commandTransportNatsOptions
	commandTransportNatsOptions = []commandnats.Option{commandnats.WithReplicas(1)}
	t.Cleanup(func() { commandTransportNatsOptions = old })
}

func TestNewCommandTransportOpensNats(t *testing.T) {
	withSingleNodeReplicas(t)
	srv := startTestNats(t)
	t.Setenv(commandnats.EnvBackend, commandnats.BackendNats)
	t.Setenv(commandnats.EnvURL, srv.ClientURL())
	bus, err := newCommandTransport(testManager(t), "agent-ops")
	if err != nil || bus == nil {
		t.Fatalf("got (%v, %v), want a bus and no error", bus, err)
	}
}

func TestNewCommandTransportRequiresTheURL(t *testing.T) {
	t.Setenv(commandnats.EnvBackend, commandnats.BackendNats)
	t.Setenv(commandnats.EnvURL, "")
	if _, err := newCommandTransport(testManager(t), "agent-ops"); err == nil || !strings.Contains(err.Error(), commandnats.EnvURL) {
		t.Fatalf("got %v, want an error naming %s", err, commandnats.EnvURL)
	}
}

func TestNewCommandTransportKeepsWaitingForAnUnreachableServer(t *testing.T) {
	t.Setenv(commandnats.EnvBackend, commandnats.BackendNats)
	t.Setenv(commandnats.EnvURL, "nats://127.0.0.1:1")
	requireKeepsWaiting(t, func() error {
		_, err := newCommandTransport(testManager(t), "agent-ops")
		return err
	})
}

func TestOpenWhenReadyFailsWhenTheBucketsCannotBePlaced(t *testing.T) {
	srv := startTestNats(t)
	oldTimeout, oldInterval := commandnats.OpenTimeout, commandnats.OpenRetryInterval
	commandnats.OpenTimeout, commandnats.OpenRetryInterval = 2*time.Second, 200*time.Millisecond
	t.Cleanup(func() { commandnats.OpenTimeout, commandnats.OpenRetryInterval = oldTimeout, oldInterval })

	conn, err := commandnats.Connect(commandnats.Config{URL: srv.ClientURL()})
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()

	done := make(chan error, 1)
	go func() {
		_, err := commandnats.OpenWhenReady(context.Background(), conn, "agent-ops", commandnats.OpenTimeout, commandnats.OpenRetryInterval, commandnats.OpenAttemptTimeout)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("want an error opening buckets on a closed connection")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("commandnats.OpenWhenReady did not give up within its own timeout")
	}
}

func TestNewCommandTransportRegistersReadiness(t *testing.T) {
	withSingleNodeReplicas(t)
	srv := startTestNats(t)
	t.Setenv(commandnats.EnvBackend, commandnats.BackendNats)
	t.Setenv(commandnats.EnvURL, srv.ClientURL())
	if _, err := newCommandTransport(testManager(t), "agent-ops"); err != nil {
		t.Fatal(err)
	}

	conn, err := commandnats.Connect(commandnats.Config{URL: srv.ClientURL()})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	check := func(req *http.Request) error { return conn.Reachable(req.Context()) }
	req := httptest.NewRequest("GET", "/readyz", nil)
	if err := check(req); err != nil {
		t.Fatalf("a reachable server: %v, want ready", err)
	}
	conn.Close()
	if err := check(req); err == nil {
		t.Fatal("want not-ready once the server is unreachable")
	}
}

// main must stop the process when COMMANDBUS_BACKEND names one this binary
// does not carry, resolved before the cluster config is loaded.
func TestMainExitsOnAnUnknownCommandTransportBackend(t *testing.T) {
	if os.Getenv(runMainEnv) == "1" {
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestMainExitsOnAnUnknownCommandTransportBackend$")
	cmd.Env = append(os.Environ(), runMainEnv+"=1", commandnats.EnvBackend+"=nosuch")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() == 0 {
		t.Fatalf("want a non-zero exit, got %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "nosuch") {
		t.Fatalf("the refusal must name the value:\n%s", out)
	}
}

func TestMainExitsWhenMemoryIsSelectedAboveOneReplica(t *testing.T) {
	if os.Getenv(runMainEnv) == "1" {
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestMainExitsWhenMemoryIsSelectedAboveOneReplica$")
	cmd.Env = append(os.Environ(), runMainEnv+"=1", commandnats.EnvBackend+"="+commandnats.BackendMemory, managerReplicasEnv+"=2")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() == 0 {
		t.Fatalf("want a non-zero exit, got %v\n%s", err, out)
	}
	if !strings.Contains(string(out), commandnats.BackendMemory) {
		t.Fatalf("the refusal must name the backend:\n%s", out)
	}
}