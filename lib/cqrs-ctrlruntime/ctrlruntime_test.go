package ctrlruntime_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	commandnats "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command-nats"
	ctrlruntime "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-ctrlruntime"
)

// fakeManager records what Apply registers. Embedding the interface leaves
// every other method nil, so an unexpected call fails the test loudly.
type fakeManager struct {
	ctrl.Manager
	readyz    map[string]healthz.Checker
	runnables []manager.Runnable
	readyErr  error
	addErr    error
}

func newFakeManager() *fakeManager {
	return &fakeManager{readyz: map[string]healthz.Checker{}}
}

func (m *fakeManager) AddReadyzCheck(name string, check healthz.Checker) error {
	if m.readyErr != nil {
		return m.readyErr
	}
	m.readyz[name] = check
	return nil
}

func (m *fakeManager) Add(r manager.Runnable) error {
	if m.addErr != nil {
		return m.addErr
	}
	m.runnables = append(m.runnables, r)
	return nil
}

func startServer(t *testing.T) *natsserver.Server {
	t.Helper()
	srv, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(),
		NoLog: true, NoSigs: true, DisableJetStreamBanner: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	if !srv.ReadyForConnections(10 * time.Second) {
		srv.Shutdown()
		t.Fatal("test nats-server never became ready")
	}
	t.Cleanup(srv.Shutdown)
	return srv
}

func TestOpenAppliesTheMemoryBackendWithoutRegisteringAnything(t *testing.T) {
	tests := []struct {
		name    string
		backend string
	}{
		{"unset means memory", ""},
		{"explicit memory", commandnats.BackendMemory},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(commandnats.EnvBackend, tc.backend)
			mgr := newFakeManager()
			tr, err := ctrlruntime.Open(mgr).Scope("ns").Replicas(1).Apply()
			if err != nil {
				t.Fatal(err)
			}
			if tr == nil {
				t.Fatal("Apply must return the opened transport")
			}
			if len(mgr.readyz) != 0 || len(mgr.runnables) != 0 {
				t.Fatalf("memory has nothing to probe or sweep, registered %d checks and %d runnables",
					len(mgr.readyz), len(mgr.runnables))
			}
		})
	}
}

func TestApplyRefusesAnInvalidBackendSelection(t *testing.T) {
	tests := []struct {
		name     string
		backend  string
		url      string
		replicas int
		wantErr  string
	}{
		{"unknown backend", "carrier-pigeon", "", 1, "not a command transport backend"},
		{"memory above one replica", "memory", "", 2, "refused with 2 replicas"},
		{"unset above one replica", "", "", 3, "refused with 3 replicas"},
		{"nats without a url", "nats", "", 1, commandnats.EnvURL},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(commandnats.EnvBackend, tc.backend)
			t.Setenv(commandnats.EnvURL, tc.url)
			mgr := newFakeManager()
			tr, err := ctrlruntime.Open(mgr).Replicas(tc.replicas).Apply()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want one containing %q", err, tc.wantErr)
			}
			if tr != nil {
				t.Fatal("a failed Apply must return no transport")
			}
			if len(mgr.readyz) != 0 || len(mgr.runnables) != 0 {
				t.Fatal("a failed Apply must register nothing")
			}
		})
	}
}

func TestBuilderMethodsChainAndLastWriteWins(t *testing.T) {
	// Replicas(2) is refused for memory; the later Replicas(1) must win.
	t.Setenv(commandnats.EnvBackend, "")
	b := ctrlruntime.Open(newFakeManager())
	if got := b.Scope("a").Replicas(2).Scope("b").Replicas(1); got != b {
		t.Fatal("fluent methods must return the same builder")
	}
	if _, err := b.Apply(); err != nil {
		t.Fatalf("the last Replicas(1) must win: %v", err)
	}
	if _, err := ctrlruntime.Open(newFakeManager()).Replicas(1).Replicas(2).Apply(); err == nil {
		t.Fatal("the last Replicas(2) must win and be refused for memory")
	}
}

func TestApplyWithNatsRegistersReadinessAndANonLeaderSweep(t *testing.T) {
	srv := startServer(t)
	t.Setenv(commandnats.EnvBackend, commandnats.BackendNats)
	t.Setenv(commandnats.EnvURL, srv.ClientURL())

	mgr := newFakeManager()
	tr, err := ctrlruntime.Open(mgr).Scope("ns").Replicas(1).
		WithOptions(commandnats.WithReplicas(1)).Apply()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tr.(*commandnats.Transport); !ok {
		t.Fatalf("transport is %T, want the nats transport", tr)
	}

	check, ok := mgr.readyz["command-transport"]
	if !ok || len(mgr.readyz) != 1 {
		t.Fatalf("want exactly the command-transport readiness check, got %v", mgr.readyz)
	}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/readyz", http.NoBody)
	if err := check(req); err != nil {
		t.Fatalf("a reachable server must report ready: %v", err)
	}

	if len(mgr.runnables) != 1 {
		t.Fatalf("want one sweep runnable, got %d", len(mgr.runnables))
	}
	r := mgr.runnables[0]
	if le, ok := r.(manager.LeaderElectionRunnable); !ok || le.NeedLeaderElection() {
		t.Fatal("the sweep must run on every replica, never only the leader")
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Start(ctx) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the sweep must end cleanly on cancel: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the sweep did not stop when its context was cancelled")
	}

	// Readiness follows the server: once it is gone the check must fail.
	srv.Shutdown()
	srv.WaitForShutdown()
	failing := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/readyz", http.NoBody)
	ctx2, cancel2 := context.WithTimeout(failing.Context(), 3*time.Second)
	defer cancel2()
	if err := check(failing.WithContext(ctx2)); err == nil {
		t.Fatal("an unreachable server must report not ready")
	}
}

func TestApplyWithNatsReportsRegistrationFailures(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*fakeManager)
		wantErr string
	}{
		{"readiness refused", func(m *fakeManager) { m.readyErr = errors.New("readyz boom") }, "readiness check"},
		{"sweep refused", func(m *fakeManager) { m.addErr = errors.New("add boom") }, "sweep"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := startServer(t)
			t.Setenv(commandnats.EnvBackend, commandnats.BackendNats)
			t.Setenv(commandnats.EnvURL, srv.ClientURL())
			mgr := newFakeManager()
			tc.mutate(mgr)
			tr, err := ctrlruntime.Open(mgr).Scope("ns").Replicas(1).
				WithOptions(commandnats.WithReplicas(1)).Apply()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want one containing %q", err, tc.wantErr)
			}
			if !strings.Contains(err.Error(), "boom") {
				t.Fatalf("the cause must be wrapped, got %v", err)
			}
			if tr != nil {
				t.Fatal("a failed registration must return no transport")
			}
		})
	}
}

func TestApplyReturnsAUsableMemoryTransport(t *testing.T) {
	t.Setenv(commandnats.EnvBackend, "")
	tr, err := ctrlruntime.Open(newFakeManager()).Replicas(1).Apply()
	if err != nil {
		t.Fatal(err)
	}
	proc := command.NewProcessor(nil)
	type ping struct{ V string }
	if err = command.Register(proc, func(c ping) (string, error) { return c.V, nil }); err != nil {
		t.Fatal(err)
	}
	command.Plug(proc).Transport(tr).Lane(command.QueueConversation).Apply()
	exec, err := command.Post(proc, ping{V: "x"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := tr.Claim(context.Background(), command.QueueConversation, "c")
	if err != nil {
		t.Fatal(err)
	}
	if task.UID != exec.ID {
		t.Fatalf("claimed %s, want %s", task.UID, exec.ID)
	}
}
