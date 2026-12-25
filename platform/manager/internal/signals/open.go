package signals

import (
	"context"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/kube"
	natsstate "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/nats"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/trigger"
)

// Collections are the three collections the module owns (design D6). The
// composition opens them over the selected backend and hands them to the
// module's entry, and to nothing else.
type Collections = store.Collections

// Sweep is a background sweep a backend needs run beside the manager.
type Sweep = store.Sweep

// OpenKube opens the module's collections over the kube backend. The expiry
// sweep is returned, not started.
func OpenKube(c client.WithWatch, ns kernel.Namespaces, opts ...kube.Option) (Collections, Sweep, error) {
	return store.OpenKube(c, ns, opts...)
}

// OpenNats opens the module's collections over the nats backend. Their sweep
// runs with the backend's own.
func OpenNats(ctx context.Context, b *natsstate.Backend) (Collections, error) {
	return store.OpenNats(ctx, b)
}

// ImportKind is the module's share of the one-time import from the kube
// backend into the nats one.
func ImportKind(src, dst Collections) natsstate.ImportKind {
	return store.ImportKind(src, dst)
}

// The consumer's bounds and the cooldown map, re-exported for the composition
// root, which may import this package and nothing beneath it.
type (
	// Bounds are the consumer's retry deadline, per-source cap and TTLs.
	Bounds = domain.Bounds
	// CooldownBook is the leader's per-source cooldown map.
	CooldownBook = domain.CooldownBook
)

// The defaults of the signal bounds (chart keys signalTtlRouted,
// signalTtlDropped, signalTtlFailed, signalRetryDeadline, maxSignalsPerSource,
// signalConsumerConcurrency).
const (
	DefaultTTLRouted           = domain.DefaultTTLRouted
	DefaultTTLDropped          = domain.DefaultTTLDropped
	DefaultTTLFailed           = domain.DefaultTTLFailed
	DefaultRetryDeadline       = domain.DefaultRetryDeadline
	DefaultMaxPerSource        = domain.DefaultMaxPerSource
	DefaultConsumerConcurrency = trigger.DefaultConsumerConcurrency
)

// NewCooldownBook builds an empty cooldown map.
func NewCooldownBook() *CooldownBook { return domain.NewCooldownBook() }

// The stored signal and its claimants, and the index that lists every signal,
// re-exported for the /state door the composition serves.
type (
	// SignalRecord is the durable message of one admitted signal.
	SignalRecord = store.SignalRecord
	// SignalClaimant is one wiring kind's claim on a signal.
	SignalClaimant = domain.SignalClaimant
)

// SignalAll lists every visible signal.
var SignalAll = store.SignalAll //nolint:gochecknoglobals // the index is shared by identity with the backends, see store.SignalAll
