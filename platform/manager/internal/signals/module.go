// Package signals is the module that owns the Signal pipeline: the
// SignalSource and SignalAdapter kinds, the signal, cooldown and receipt
// records, the rules that admit and route a signal, the /signal/inbound
// accept step and the in.signal queue's consumer (manager-modulith design D3).
// It composes itself — Entry registers its handlers and returns its triggers —
// and another module reaches it through contract/ alone.
package signals

import (
	"context"
	"errors"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/adapterkit"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/trigger"
)

// Name is the module's name, the one a caller addresses it by.
const Name kernel.ModuleName = "signals"

// Adapter is what the SignalAdapter handler injects into the workloads it
// renders.
type Adapter struct {
	// ManagerURL is injected as MANAGER_URL (the signal contract endpoint).
	ManagerURL string
	// MasterToken derives per-adapter contract tokens; empty disables auth
	// injection.
	MasterToken string
	// DeriveToken derives one adapter's contract token from the master token.
	// The derivation is the channels side's; the module is handed it.
	DeriveToken func(master, adapter string) string
	// FloorServiceAccount is the release's floor account.
	FloorServiceAccount string
	// ConversationNamespace is injected as CONVERSATION_NAMESPACE.
	ConversationNamespace string
}

// Deps is what the module needs from the composition. The module's own
// collections are handed in, so it is given only its own state.
type Deps struct {
	// Client reads and writes the SignalSource and SignalAdapter CRs and their
	// workloads. Its cache backs the triggers' event mapping too.
	Client client.Client
	// Reader reads the objects that stay Kubernetes objects under any backend
	// (the SignalSource, the Lease), uncached as production's API reader is.
	Reader client.Reader
	// Scheme owns the workloads the adapter handler renders.
	Scheme *runtime.Scheme
	// Namespaces places the SignalSource reads (control).
	Namespaces kernel.Namespaces
	// Collections are the Signals, Cooldowns and Receipts collections.
	Collections store.Collections
	// AdapterState releases a deleted SignalSource's adapter-state keys.
	AdapterState state.Collection[string]
	// Activity records the loud Failed/Dropped surfacing. Nil is inert.
	Activity *activity.Log
	// IconSync fetches spec.icon. Nil in a test without one.
	IconSync *iconsync.Syncer
	// Cooldowns is the leader's per-source cooldown map, shared with the HTTP
	// surface that reports on it.
	Cooldowns *domain.CooldownBook
	// SchemaChecks compiles and applies a configSchema — the rule belongs to
	// the wiring side, handed in so the module never imports it.
	SchemaChecks adapterkit.SchemaChecks
	// Identity is the fallback for status.consumedBy: this replica's name.
	Identity string
	// Bounds are the consumer's retry deadline, per-source cap and TTLs.
	Bounds domain.Bounds
	// Concurrency is SIGNAL_CONSUMER_CONCURRENCY. Zero is the default.
	Concurrency int
	// Adapter configures the workloads the SignalAdapter handler renders.
	Adapter Adapter
	// Tuning overrides the consumer's requeue delays (tests).
	Tuning Tuning
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Tuning overrides the consumer's requeue delays.
type Tuning struct {
	RetryInterval time.Duration
	OrderRetry    time.Duration
}

func (d Deps) validate() error {
	var missing []string
	if d.Client == nil {
		missing = append(missing, "Client")
	}
	if d.Reader == nil {
		missing = append(missing, "Reader")
	}
	if d.Collections.Signals == nil || d.Collections.Cooldowns == nil || d.Collections.Receipts == nil {
		missing = append(missing, "Collections")
	}
	if len(missing) > 0 {
		return fmt.Errorf("module %q: missing dependencies: %v", Name, missing)
	}
	return nil
}

// Entry is the module's composition function: it registers the handlers on env
// and returns the triggers the caller attaches to the controller manager.
func Entry(d Deps) module.Entry {
	return func(env module.Env) ([]module.Trigger, error) {
		if err := d.validate(); err != nil {
			return nil, err
		}
		peers := handler.Peers{Commands: env.Commands, Queries: env.Queries}
		consumer := newConsumer(d, peers)
		sources := &handler.Sources{
			Client: d.Client, Signals: d.Collections.Signals, Cooldowns: d.Collections.Cooldowns,
			Receipts: d.Collections.Receipts, IconSync: d.IconSync, Checks: d.SchemaChecks, Peers: peers,
		}
		adapters := &handler.Adapters{
			Client: d.Client, Scheme: d.Scheme, ManagerURL: d.Adapter.ManagerURL, MasterToken: d.Adapter.MasterToken,
			DeriveToken: d.Adapter.DeriveToken, FloorServiceAccount: d.Adapter.FloorServiceAccount,
			ConversationNamespace: d.Adapter.ConversationNamespace, IconSync: d.IconSync, Checks: d.SchemaChecks,
		}
		ingest, err := newIngest(d, env, peers)
		if err != nil {
			return nil, err
		}
		signalTrigger := &trigger.Signal{
			Commands: env.Commands, Feed: signalFeed(d.Collections.Signals),
			Namespace: d.Namespaces.Control, Concurrency: d.Concurrency,
		}
		consumer.Kick = signalTrigger.Kick
		if err := errors.Join(
			command.RegisterWithContext(env.Commands, consumer.Reconcile),
			command.RegisterWithContext(env.Commands, sources.Reconcile),
			command.RegisterWithContext(env.Commands, adapters.Reconcile),
			command.RegisterWithContext(env.Commands, ingest.accept.Handle),
		); err != nil {
			return nil, fmt.Errorf("module %q: register handlers: %w", Name, err)
		}
		return []module.Trigger{
			signalTrigger,
			&trigger.Source{Reader: d.Client, AdapterState: d.AdapterState, Commands: env.Commands},
			&trigger.Adapter{Commands: env.Commands},
			ingest.trigger,
		}, nil
	}
}

func newConsumer(d Deps, peers handler.Peers) *handler.Consumer {
	return &handler.Consumer{
		Reader: d.Reader, Namespace: d.Namespaces.Control,
		Signals: d.Collections.Signals, CooldownWindows: d.Collections.Cooldowns, Receipts: d.Collections.Receipts,
		Cooldowns: d.Cooldowns, Activity: d.Activity, Peers: peers, Identity: d.Identity, Bounds: d.Bounds,
		RetryInterval: d.Tuning.RetryInterval, OrderRetry: d.Tuning.OrderRetry, Now: d.Now,
	}
}

// ingestSide is what the in.signal lane is made of: the accept handler that
// posts to it and the trigger that consumes it.
type ingestSide struct {
	lane    *command.Processor
	accept  *handler.Accept
	trigger *trigger.Ingest
}

// newIngest builds the in.signal lane: a processor bound to it, with the
// ingest command registered and keyed by source plus initiationId, the accept
// step that posts to it, and the consumer pool that drains it.
func newIngest(d Deps, env module.Env, peers handler.Peers) (ingestSide, error) {
	h := &handler.Ingest{
		Reader: d.Reader, Namespace: d.Namespaces.Control, Signals: d.Collections.Signals,
		Activity: d.Activity, Peers: peers,
	}
	lane := command.NewProcessor(nil)
	command.Plug(lane).Transport(env.Bus).Lane(command.QueueSignal).Apply()
	if err := errors.Join(
		command.RegisterWithContext(lane, h.Handle),
		command.Route(lane, handler.IngestKey),
	); err != nil {
		return ingestSide{}, fmt.Errorf("module %q: build the in.signal lane: %w", Name, err)
	}
	pool, err := trigger.NewIngest(env.Bus, lane.Dispatch)
	if err != nil {
		return ingestSide{}, err
	}
	accept := &handler.Accept{Reader: d.Reader, Namespace: d.Namespaces.Control, Activity: d.Activity, Ingest: lane}
	return ingestSide{lane: lane, accept: accept, trigger: pool}, nil
}

// signalFeed is the Signals collection's change feed as the trigger reads it.
func signalFeed(c state.Expiring[store.SignalRecord]) trigger.Feed {
	return trigger.Feed{
		Open: func(ctx context.Context, resume state.Revision) (<-chan trigger.FeedEvent, error) {
			events, err := c.Watch(ctx, resume)
			if err != nil {
				return nil, err
			}
			out := make(chan trigger.FeedEvent)
			go func() {
				defer close(out)
				for ev := range events {
					fe := trigger.FeedEvent{Key: ev.Key, Resume: ev.Resume, Bookmark: ev.Type == state.EventBookmark}
					select {
					case out <- fe:
					case <-ctx.Done():
						return
					}
				}
			}()
			return out, nil
		},
		List: func(ctx context.Context) ([]state.Key, error) {
			all, err := c.List(ctx, store.SignalAll, "")
			keys := make([]state.Key, 0, len(all))
			for i := range all {
				keys = append(keys, state.Key(all[i].Name))
			}
			return keys, err
		},
	}
}
