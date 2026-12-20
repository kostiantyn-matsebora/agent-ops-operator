package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/consumer"
	commandbusmemory "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	commandnats "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command-nats"
)

// commandTransportBackendEnv selects the command bus backend (design D-1 of
// openspec/changes/async-command-bus/), independent of STATE_BACKEND — an
// install may run the kube state store with the nats command bus, or the
// reverse. Unset means the memory backend: safe for a direct run or a
// single-replica install, refused outright above one replica (task 4.4).
const commandTransportBackendEnv = "COMMANDBUS_BACKEND"

const (
	commandTransportBackendMemory = "memory"
	commandTransportBackendNats   = "nats"
)

// commandTransportNatsURLEnv, commandTransportNatsUserEnv and commandTransportNatsPasswordEnv
// are the command bus's OWN variables (design D-1: "it never reads
// NATS_*") — a shared name with the state store's own NATS_URL/NATS_USER/
// NATS_PASSWORD would let one install's two backends silently share a
// connection the design explicitly keeps independent.
const (
	commandTransportNatsURLEnv      = "COMMANDBUS_NATS_URL"
	commandTransportNatsUserEnv     = "COMMANDBUS_NATS_USER"
	commandTransportNatsPasswordEnv = "COMMANDBUS_NATS_PASSWORD"
	// commandTransportNatsReplicasEnv is the replica count every bucket is created
	// with, passed through as the chart gives it. The manager has no default
	// of its own and does not look at the server.
	commandTransportNatsReplicasEnv = "COMMANDBUS_NATS_REPLICAS"
)

// commandTransportConsumerConcurrencyEnv sizes every consumer.Pool this process
// runs (task 4.2) — one knob for all of them, matching
// SIGNAL_CONSUMER_CONCURRENCY's own shape one section over. Registering a
// real pool per queue is section 5/6's job; this env var exists now so
// their wiring has nothing left to invent.
const commandTransportConsumerConcurrencyEnv = "COMMANDBUS_CONSUMER_CONCURRENCY"

// defaultCommandTransportConsumerConcurrency is a small, safe starting point — a
// queue bench settles the real number later (design D-13's own "numbers
// the proposal names explicitly as provisional").
const defaultCommandTransportConsumerConcurrency = 4

// commandTransportConsumerConcurrency resolves the per-pool concurrency every
// consumer.Pool this process runs is built with — read once here so
// section 5/6's own wiring, registering the real per-queue pools against
// the Bus this file opens, has nothing left to invent.
func commandTransportConsumerConcurrency() int {
	return envInt(commandTransportConsumerConcurrencyEnv, defaultCommandTransportConsumerConcurrency)
}

// commandTransportHandlerTimeoutEnv bounds how long one message may be processed by a
// consumer pool. At the deadline the handler's context is cancelled and the
// attempt is failed with a retryable code, so a message is never processed for
// ever. The default is the bound the bus's lease has always been.
const commandTransportHandlerTimeoutEnv = "COMMANDBUS_HANDLER_TIMEOUT"

func commandTransportHandlerTimeout() time.Duration {
	return envDurationOr(commandTransportHandlerTimeoutEnv, consumer.DefaultHandlerTimeout)
}

// The adapters whose acknowledgement is only their receipt of a message
// (design D-17: the console), comma separated. The manager consumes a message at
// that acknowledgement; every other adapter reports done or failed within the
// delivery TTL its acknowledgement starts. An explicitly empty value means none.
const (
	channelReceiptAdaptersEnv     = "CHANNEL_RECEIPT_ADAPTERS"
	defaultChannelReceiptAdapters = "console"
)

// channelReceiptAdapters is the list of receipt adapters.
func channelReceiptAdapters() []string {
	raw, ok := os.LookupEnv(channelReceiptAdaptersEnv)
	if !ok {
		raw = defaultChannelReceiptAdapters
	}
	var out []string
	for _, name := range strings.Split(raw, ",") {
		if name = strings.TrimSpace(name); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// The delivery TTL of each kind of outbound message (design D-17): how long an
// adapter has, from acknowledging a message, to report it done before the manager
// fails it. Each is a Go duration; unset keeps the inventory's declared value.
var channelDeliveryTTLEnvs = map[command.Kind]string{
	command.KindOutStable:             "CHANNEL_DELIVERY_TTL_STABLE",
	command.KindOutEphemeral:          "CHANNEL_DELIVERY_TTL_EPHEMERAL",
	command.KindOutTopic:              "CHANNEL_DELIVERY_TTL_TOPIC",
	command.KindOutDeleteConversation: "CHANNEL_DELIVERY_TTL_DELETE_CONVERSATION",
}

// channelInventory is the default inventory with each outbound kind's delivery
// TTL read from the environment.
func channelInventory() []command.Declaration {
	inv := command.DefaultInventory()
	for i := range inv {
		if inv[i].Queue != command.OutFamily {
			continue
		}
		if env, ok := channelDeliveryTTLEnvs[inv[i].Kind]; ok {
			inv[i].Policy.DeliveryTTL = envDurationOr(env, inv[i].Policy.DeliveryTTL)
		}
	}
	return inv
}

// managerReplicasEnv names this release's manager replica count. The chart
// wires it from .Values.replicas, the SAME value that already sets the
// Deployment's own spec.replicas — not a second, independently-settable
// number — so there is exactly one place "how many replicas" is decided.
// Unset (a direct run, outside the chart) defaults to one.
const managerReplicasEnv = "MANAGER_REPLICAS"

// commandTransportOpenTimeout bounds how long startup waits for the command
// bus's own buckets to be placed. Zero, the default, waits until they are:
// the startup probe decides when that is too long, never the manager.
var commandTransportOpenTimeout time.Duration

// commandTransportOpenAttemptTimeout bounds one attempt to open the bus.
const commandTransportOpenAttemptTimeout = 15 * time.Second

// commandTransportOpenRetryInterval is how long newNatsCommandTransport waits between
// attempts while commandTransportOpenTimeout has not yet elapsed.
var commandTransportOpenRetryInterval = 3 * time.Second

// commandTransportNatsOptions lets a test narrow the Options commandnats.Open
// is called with — WithReplicas(1) against a single-node embedded
// nats-server, which refuses the backend's own 3-replica default outright.
// Production passes none, so a real install gets commandbus/nats's own
// no replica count of their own.
var commandTransportNatsOptions []commandnats.Option

// commandTransportBackendFromEnv resolves the selected backend name and refuses,
// by name, both a backend this binary does not carry AND memory selected
// above one replica (design D-13, task 4.4) — pure, reading only env vars,
// so main calls it before anything touches a cluster or a server, exactly
// as it already does for stateBackendFromEnv.
func commandTransportBackendFromEnv() (string, error) {
	name := strings.TrimSpace(os.Getenv(commandTransportBackendEnv))
	switch name {
	case "":
		name = commandTransportBackendMemory
	case commandTransportBackendMemory, commandTransportBackendNats:
	default:
		return "", fmt.Errorf("%s=%q is not a command bus backend this manager carries (known: %s, %s)",
			commandTransportBackendEnv, name, commandTransportBackendMemory, commandTransportBackendNats)
	}
	if replicas := managerReplicas(); name == commandTransportBackendMemory && replicas > 1 {
		return "", fmt.Errorf(
			"%s=%s is refused with %s=%d: the memory backend keeps its tasks in one process's heap, "+
				"invisible to every other replica — set %s=%s for a multi-replica install",
			commandTransportBackendEnv, commandTransportBackendMemory, managerReplicasEnv, replicas,
			commandTransportBackendEnv, commandTransportBackendNats)
	}
	return name, nil
}

// managerReplicas resolves this release's replica count. envInt's own
// "unparseable or non-positive falls back to def" is exactly the floor a
// replica count needs — zero or negative replicas is not a real
// deployment, so it is read as the single-process default instead of a
// value that would make memory's refusal above never trigger.
func managerReplicas() int {
	return envInt(managerReplicasEnv, 1)
}

// newCommandTransport opens backend — already resolved and validated by
// commandTransportBackendFromEnv — and registers the nats backend's readiness
// check (task 4.3); the memory backend keeps nothing that can ever be
// unreachable, so it registers none. Building the consumer.Pool(s) that
// claim from the returned Bus is section 5/6's job, once a real
// HandlerFunc exists to register against it; this function only ever
// returns an opened command.Transport.
func newCommandTransport(mgr ctrl.Manager, namespace, backend string) (command.Transport, error) {
	switch backend {
	case commandTransportBackendMemory:
		return commandbusmemory.Open(commandbusmemory.WithInventory(channelInventory())), nil
	case commandTransportBackendNats:
		return newNatsCommandTransport(mgr, namespace)
	}
	return nil, fmt.Errorf("%s=%q is not a command bus backend this manager carries", commandTransportBackendEnv, backend)
}

// newNatsCommandTransport reads the command bus's own nats variables (never
// NATS_*, design D-1), connects, and opens the bus scoped to namespace —
// the same scoping newStateStores's own nats path uses, so the two
// backends may still share one server without their buckets colliding
// (commandbus/nats's own package doc).
func newNatsCommandTransport(mgr ctrl.Manager, namespace string) (command.Transport, error) {
	url := strings.TrimSpace(os.Getenv(commandTransportNatsURLEnv))
	if url == "" {
		return nil, fmt.Errorf("commandbus/nats: %s is required when %s=%s", commandTransportNatsURLEnv, commandTransportBackendEnv, commandTransportBackendNats)
	}
	conn, err := commandnats.Connect(commandnats.Config{
		URL:      url,
		User:     os.Getenv(commandTransportNatsUserEnv),
		Password: os.Getenv(commandTransportNatsPasswordEnv),
		Replicas: envInt(commandTransportNatsReplicasEnv, 0),
	})
	if err != nil {
		return nil, fmt.Errorf("command bus: %w", err)
	}

	bus, err := commandnats.OpenWhenReady(context.Background(), conn, namespace, commandTransportOpenTimeout, commandTransportOpenRetryInterval, commandTransportOpenAttemptTimeout,
		append([]commandnats.Option{commandnats.WithInventory(channelInventory())}, commandTransportNatsOptions...)...)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("opening the nats command bus: %w", err)
	}

	if len(bus.Retired) > 0 {
		ctrl.Log.WithName("command-bus").Info("deleted the streams of the earlier log-based bus", "streams", bus.Retired)
	}
	if err := mgr.AddReadyzCheck("command-bus", commandTransportReadinessCheck(conn)); err != nil {
		return nil, fmt.Errorf("registering the command bus's readiness check: %w", err)
	}
	if err := mgr.Add(commandTransportSweep{bus: bus}); err != nil {
		return nil, fmt.Errorf("registering the command bus's sweep: %w", err)
	}
	return bus, nil
}


// commandTransportReadinessCheck reports not ready while the nats server cannot
// be reached (design D-13: "the manager reports not ready while the bus is
// unreachable") — unconditional, unlike the state store's own readiness
// check, because the command bus carries no leader-gated one-time import
// to also gate on.
func commandTransportReadinessCheck(conn *commandnats.Conn) healthz.Checker {
	return func(req *http.Request) error {
		return conn.Reachable(req.Context())
	}
}

// commandTransportSweep runs the nats bus's background sweep (commandbus/nats Run):
// it removes the entries of consumed tasks once their grace has passed, closes a
// lapsed task whose attempts are spent, and lets the mirror forget what the
// log's limits dropped. EVERY replica runs it, never only the leader: each
// replica's mirror holds its own list of consumed tasks, and a removal done
// twice is harmless.
type commandTransportSweep struct{ bus *commandnats.Transport }

func (s commandTransportSweep) Start(ctx context.Context) error {
	s.bus.Run(ctx)
	return nil
}

// NeedLeaderElection is false: see commandTransportSweep.
func (commandTransportSweep) NeedLeaderElection() bool { return false }
