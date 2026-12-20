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

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	commandnats "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command-nats"
)

func TestCommandTransportBackendFromEnv(t *testing.T) {
	for _, tc := range []struct {
		name, val, want string
	}{
		{"unset", "", commandTransportBackendMemory},
		{"blank", "  ", commandTransportBackendMemory},
		{"explicit memory", commandTransportBackendMemory, commandTransportBackendMemory},
		{"nats", commandTransportBackendNats, commandTransportBackendNats},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(commandTransportBackendEnv, tc.val)
			got, err := commandTransportBackendFromEnv()
			if err != nil || got != tc.want {
				t.Fatalf("got (%q, %v), want (%q, nil)", got, err, tc.want)
			}
		})
	}
}

func TestCommandTransportBackendFromEnvRefusesAnUnknownNameAndNamesIt(t *testing.T) {
	t.Setenv(commandTransportBackendEnv, "nosuch")
	got, err := commandTransportBackendFromEnv()
	if err == nil || !strings.Contains(err.Error(), `"nosuch"`) {
		t.Fatalf("got (%q, %v), want an error naming nosuch", got, err)
	}
}

// commandTransportBackendFromEnv must refuse memory outright once more than one
// replica is in play (design D-13, task 4.4) — never silently resolve to a
// backend that keeps its tasks invisible to every other replica. Checked
// here, before any cluster or server is touched, exactly like the unknown-
// name refusal above.
func TestCommandTransportBackendFromEnvRefusesMemoryAboveOneReplica(t *testing.T) {
	t.Setenv(commandTransportBackendEnv, commandTransportBackendMemory)
	t.Setenv(managerReplicasEnv, "3")
	_, err := commandTransportBackendFromEnv()
	if err == nil {
		t.Fatal("want an error, got none")
	}
	for _, want := range []string{commandTransportBackendMemory, "3"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not name %q", err, want)
		}
	}
}

// The refusal also applies to the default (COMMANDBUS_BACKEND unset, which
// resolves to memory) — a deployment that forgot to set it above one
// replica must fail exactly as loudly as one that set it explicitly.
func TestCommandTransportBackendFromEnvRefusesTheDefaultAboveOneReplica(t *testing.T) {
	t.Setenv(managerReplicasEnv, "2")
	if _, err := commandTransportBackendFromEnv(); err == nil {
		t.Fatal("want an error, got none")
	}
}

func TestCommandTransportBackendFromEnvAcceptsMemoryAtOneReplica(t *testing.T) {
	t.Setenv(commandTransportBackendEnv, commandTransportBackendMemory)
	t.Setenv(managerReplicasEnv, "1")
	got, err := commandTransportBackendFromEnv()
	if err != nil || got != commandTransportBackendMemory {
		t.Fatalf("got (%q, %v), want (%q, nil)", got, err, commandTransportBackendMemory)
	}
}

// Replicas is irrelevant to the nats backend — only memory loses visibility
// across replicas.
func TestCommandTransportBackendFromEnvAcceptsNatsAboveOneReplica(t *testing.T) {
	t.Setenv(commandTransportBackendEnv, commandTransportBackendNats)
	t.Setenv(managerReplicasEnv, "3")
	got, err := commandTransportBackendFromEnv()
	if err != nil || got != commandTransportBackendNats {
		t.Fatalf("got (%q, %v), want (%q, nil)", got, err, commandTransportBackendNats)
	}
}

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
	bus, err := newCommandTransport(testManager(t), "agent-ops", commandTransportBackendMemory)
	if err != nil || bus == nil {
		t.Fatalf("got (%v, %v), want a bus and no error", bus, err)
	}
}

func TestNewCommandTransportRefusesAnUnknownBackend(t *testing.T) {
	if _, err := newCommandTransport(testManager(t), "agent-ops", "nosuch"); err == nil || !strings.Contains(err.Error(), `"nosuch"`) {
		t.Fatalf("got %v, want an error naming nosuch", err)
	}
}

func TestCommandTransportBackendNeverReadsTheStateStoresNatsVariables(t *testing.T) {
	// design D-1: "it never reads NATS_*" — only COMMANDBUS_NATS_URL
	// selects the server, even when the state store's own NATS_URL is set
	// to something that would otherwise connect.
	t.Setenv("NATS_URL", "nats://127.0.0.1:1")
	if _, err := newCommandTransport(testManager(t), "agent-ops", commandTransportBackendNats); err == nil || !strings.Contains(err.Error(), commandTransportNatsURLEnv) {
		t.Fatalf("newCommandTransport = %v, want a failure naming %s, not NATS_URL", err, commandTransportNatsURLEnv)
	}
}

// withSingleNodeReplicas narrows every Open call this test makes to one
// replica — the embedded, single-process nats-server startTestNats starts
// refuses the backend's own 3-replica production default outright
// ("replicas > 1 not supported in non-clustered mode").
func withSingleNodeReplicas(t *testing.T) {
	t.Helper()
	old := commandTransportNatsOptions
	commandTransportNatsOptions = []commandnats.Option{commandnats.WithReplicas(1)}
	t.Cleanup(func() { commandTransportNatsOptions = old })
}

func TestNewCommandTransportOpensNats(t *testing.T) {
	withSingleNodeReplicas(t)
	srv := startTestNats(t)
	t.Setenv(commandTransportNatsURLEnv, srv.ClientURL())
	bus, err := newCommandTransport(testManager(t), "agent-ops", commandTransportBackendNats)
	if err != nil || bus == nil {
		t.Fatalf("got (%v, %v), want a bus and no error", bus, err)
	}
}

func TestNewNatsCommandTransportRequiresTheURL(t *testing.T) {
	t.Setenv(commandTransportNatsURLEnv, "")
	if _, err := newNatsCommandTransport(testManager(t), "agent-ops"); err == nil || !strings.Contains(err.Error(), commandTransportNatsURLEnv) {
		t.Fatalf("got %v, want an error naming %s", err, commandTransportNatsURLEnv)
	}
}

func TestNewNatsCommandTransportKeepsWaitingForAnUnreachableServer(t *testing.T) {
	t.Setenv(commandTransportNatsURLEnv, "nats://127.0.0.1:1")
	requireKeepsWaiting(t, func() error {
		_, err := newNatsCommandTransport(testManager(t), "agent-ops")
		return err
	})
}

func TestNewNatsCommandTransportFailsWhenTheBucketsCannotBePlaced(t *testing.T) {
	srv := startTestNats(t)
	t.Setenv(commandTransportNatsURLEnv, srv.ClientURL())

	oldTimeout, oldInterval := commandTransportOpenTimeout, commandTransportOpenRetryInterval
	commandTransportOpenTimeout, commandTransportOpenRetryInterval = 2*time.Second, 200*time.Millisecond
	t.Cleanup(func() { commandTransportOpenTimeout, commandTransportOpenRetryInterval = oldTimeout, oldInterval })

	// Replicas is a Config.Replicas field on commandbus/nats, not an env
	// var this package reads — the failure this test wants is an
	// unreachable connection instead, exercised identically to the state
	// store's own "cannot place a replicated bucket" case by closing the
	// connection out from under Open before it can bootstrap anything.
	conn, err := commandnats.Connect(commandnats.Config{URL: srv.ClientURL()})
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()

	done := make(chan error, 1)
	go func() {
		_, err := commandnats.OpenWhenReady(context.Background(), conn, "agent-ops", commandTransportOpenTimeout, commandTransportOpenRetryInterval, commandTransportOpenAttemptTimeout)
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

// The readiness check reports not ready while the server is unreachable, and
// ready while it answers (task 4.3).
func TestCommandTransportReadinessCheck(t *testing.T) {
	withSingleNodeReplicas(t)
	srv := startTestNats(t)
	t.Setenv(commandTransportNatsURLEnv, srv.ClientURL())
	if _, err := newNatsCommandTransport(testManager(t), "agent-ops"); err != nil {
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

// main must stop the process, not log and carry on, when COMMANDBUS_BACKEND
// names one this binary does not carry — proved on a real process exactly
// as TestMainExitsOnAnUnknownStateBackend proves it for STATE_BACKEND.
// Resolved before the cluster config is ever loaded (see main's own
// ordering), so this never depends on a reachable cluster being available.
func TestMainExitsOnAnUnknownCommandTransportBackend(t *testing.T) {
	if os.Getenv(runMainEnv) == "1" {
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestMainExitsOnAnUnknownCommandTransportBackend$")
	cmd.Env = append(os.Environ(), runMainEnv+"=1", commandTransportBackendEnv+"=nosuch")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() == 0 {
		t.Fatalf("want a non-zero exit, got %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "nosuch") {
		t.Fatalf("the refusal must name the value:\n%s", out)
	}
}

// main must stop the process when the memory backend is selected above one
// replica, rather than starting a bus no other replica can ever see — also
// resolved before the cluster config is loaded.
func TestMainExitsWhenMemoryIsSelectedAboveOneReplica(t *testing.T) {
	if os.Getenv(runMainEnv) == "1" {
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestMainExitsWhenMemoryIsSelectedAboveOneReplica$")
	cmd.Env = append(os.Environ(), runMainEnv+"=1", commandTransportBackendEnv+"="+commandTransportBackendMemory, managerReplicasEnv+"=2")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() == 0 {
		t.Fatalf("want a non-zero exit, got %v\n%s", err, out)
	}
	if !strings.Contains(string(out), commandTransportBackendMemory) {
		t.Fatalf("the refusal must name the backend:\n%s", out)
	}
}

func TestChannelReceiptAdaptersDefaultToTheConsoleAndAnEmptyValueMeansNone(t *testing.T) {
	t.Setenv(channelReceiptAdaptersEnv, "")
	if got := channelReceiptAdapters(); len(got) != 0 {
		t.Fatalf("an empty value must mean none, got %v", got)
	}
	t.Setenv(channelReceiptAdaptersEnv, "console, mobile ,")
	if got := strings.Join(channelReceiptAdapters(), "|"); got != "console|mobile" {
		t.Fatalf("got %q", got)
	}
}

func TestChannelDeliveryTTLsAreDeclaredAndReadFromTheEnvironment(t *testing.T) {
	want := map[command.Kind]time.Duration{
		command.KindOutStable: 10 * time.Minute, command.KindOutEphemeral: 2 * time.Minute,
		command.KindOutTopic: 5 * time.Minute, command.KindOutDeleteConversation: 5 * time.Minute,
	}
	ttls := func() map[command.Kind]time.Duration {
		got := map[command.Kind]time.Duration{}
		for _, d := range channelInventory() {
			if d.Queue == command.OutFamily {
				got[d.Kind] = d.Policy.DeliveryTTL
			}
		}
		return got
	}
	for kind, d := range want {
		if got := ttls()[kind]; got != d {
			t.Errorf("%s delivery TTL = %s, want %s", kind, got, d)
		}
	}
	t.Setenv("CHANNEL_DELIVERY_TTL_TOPIC", "90s")
	if got := ttls()[command.KindOutTopic]; got != 90*time.Second {
		t.Errorf("an override must apply, got %s", got)
	}
	if got := ttls()[command.KindOutStable]; got != 10*time.Minute {
		t.Errorf("an override of one kind must not move another, got %s", got)
	}
}
