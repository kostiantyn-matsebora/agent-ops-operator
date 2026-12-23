package nats

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
)

// The standard backend-selection contract, identical in every application
// using this transport. Unset means the memory backend: safe for a direct run
// or a single-replica install, refused outright above one replica.
const (
	EnvBackend    = "COMMANDBUS_BACKEND"
	BackendMemory = "memory"
	BackendNats   = "nats"
)

// The open wait. OpenTimeout zero (the default) waits until the buckets are
// placed — the startup probe decides when that is too long, never the
// transport. Each attempt is bounded on its own so a request the server never
// answers costs one attempt, not the whole wait.
//
//nolint:gochecknoglobals // process-wide open-wait tuning an application and its tests set before OpenFromEnv
var (
	OpenTimeout       time.Duration
	OpenRetryInterval = 3 * time.Second
)

const OpenAttemptTimeout = 15 * time.Second

// BackendFromEnv reads the selected backend and refuses, by name, both a
// backend this transport does not carry AND memory selected above one replica
// — the memory backend keeps its tasks in one process's heap, invisible to
// every other replica. replicas is the application's own replica count.
func BackendFromEnv(replicas int) (string, error) {
	name := strings.TrimSpace(os.Getenv(EnvBackend))
	switch name {
	case "":
		name = BackendMemory
	case BackendMemory, BackendNats:
	default:
		return "", fmt.Errorf("%s=%q is not a command transport backend (known: %s, %s)",
			EnvBackend, name, BackendMemory, BackendNats)
	}
	if name == BackendMemory && replicas > 1 {
		return "", fmt.Errorf(
			"%s=%s is refused with %d replicas: the memory backend keeps its tasks in one process's heap, "+
				"invisible to every other replica — set %s=%s for a multi-replica install",
			EnvBackend, BackendMemory, replicas, EnvBackend, BackendNats)
	}
	return name, nil
}

// Setup is an opened transport plus the handles its lifecycle needs. Conn is
// nil for the memory backend, which keeps nothing that can be unreachable and
// runs no sweep.
type Setup struct {
	Transport command.Transport
	Conn      *Conn
}

// Readiness reports not ready while the server is unreachable, or nil when the
// backend has nothing to be unreachable (memory).
func (s Setup) Readiness() func(context.Context) error {
	if s.Conn == nil {
		return nil
	}
	return s.Conn.Reachable
}

// Sweep runs the transport's background sweep, or nil when the backend has
// none (memory). It runs on EVERY replica, never only the leader.
func (s Setup) Sweep() func(context.Context) {
	if t, ok := s.Transport.(*Transport); ok {
		return t.Run
	}
	return nil
}

// OpenFromEnv chooses and opens the transport from the standard environment:
// the backend selection, the NATS connection config, the queue inventory and
// its delivery TTLs are all the transport's own contract, read here once for
// every application. scope namespaces the buckets; replicas is the
// application's replica count; opts narrow the NATS Open (a test uses
// WithReplicas(1) against a single-node server).
func OpenFromEnv(scope string, replicas int, opts ...Option) (Setup, error) {
	backend, err := BackendFromEnv(replicas)
	if err != nil {
		return Setup{}, err
	}
	inv := command.InventoryFromEnv()
	switch backend {
	case BackendMemory:
		return Setup{Transport: memory.Open(memory.WithInventory(inv))}, nil
	case BackendNats:
		cfg := ConfigFromEnv()
		if cfg.URL == "" {
			return Setup{}, fmt.Errorf("%s is required when %s=%s", EnvURL, EnvBackend, BackendNats)
		}
		conn, err := Connect(cfg)
		if err != nil {
			return Setup{}, fmt.Errorf("command transport: %w", err)
		}
		bus, err := OpenWhenReady(context.Background(), conn, scope, OpenTimeout, OpenRetryInterval, OpenAttemptTimeout,
			append([]Option{WithInventory(inv)}, opts...)...)
		if err != nil {
			conn.Close()
			return Setup{}, fmt.Errorf("opening the nats command transport: %w", err)
		}
		return Setup{Transport: bus, Conn: conn}, nil
	}
	return Setup{}, fmt.Errorf("%s=%q is not a command transport backend", EnvBackend, backend)
}
