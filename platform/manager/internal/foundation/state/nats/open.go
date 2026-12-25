package nats

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// The bucket/object-store names of the closed inventory (design D-1), before
// Scope's own prefix (bucketName): one per kind, so per-kind history, limits
// and replica count stay independent.
const (
	bucketConversations = "conversations"
	bucketRuns          = "runs"
	bucketAdapterState  = "adapterstate"
	objectStoreBlobs    = "blobs"
	objectStoreIcons    = "icons"
)

// legacyBuckets are buckets an earlier release created and no code opens now:
// the command bus once kept its tasks, id marks and dead letters in KV buckets
// before it moved to append-only logs. Nothing reads or writes them, so
// nothing would ever remove them: opening the stores does. The list is closed
// and names only those three, never "anything not in the inventory".
var legacyBuckets = []string{"tasks", "ids", "dead"}

// retireLegacyBuckets deletes each legacy bucket that exists and reports the
// ones it removed. A bucket that is not there is the normal case.
func (b *Backend) retireLegacyBuckets(ctx context.Context) ([]string, error) {
	var removed []string
	for _, base := range legacyBuckets {
		err := b.conn.js.DeleteKeyValue(ctx, bucketName(b.scope, base))
		switch {
		case err == nil:
			removed = append(removed, bucketName(b.scope, base))
		case errors.Is(err, jetstream.ErrBucketNotFound):
		default:
			return removed, fmt.Errorf("nats: retire legacy bucket %q: %w", base, err)
		}
	}
	return removed, nil
}

// Option adjusts how OpenStores opens a collection.
type Option func(*openConfig)

type openConfig struct {
	sweepInterval time.Duration
	// orphanInterval is the period of the sweep that removes what no
	// conversation owns (cascade.go).
	orphanInterval time.Duration
	// attemptTimeout bounds one OpenStoresWhenReady attempt.
	attemptTimeout time.Duration
}

// WithSweepInterval overrides the expiry sweep's period, for a test that must
// observe a sweep inside its own timeout.
func WithSweepInterval(d time.Duration) Option {
	return func(c *openConfig) { c.sweepInterval = d }
}

// WithOpenAttemptTimeout bounds each attempt OpenStoresWhenReady makes, so a
// request the server never answers costs one attempt and not the whole budget.
func WithOpenAttemptTimeout(d time.Duration) Option {
	return func(c *openConfig) { c.attemptTimeout = d }
}

func newOpenConfig(opts []Option) openConfig {
	cfg := openConfig{sweepInterval: DefaultSweepInterval, orphanInterval: DefaultOrphanSweepInterval, attemptTimeout: DefaultOpenAttemptTimeout}
	for _, o := range opts {
		o(&cfg)
	}
	return cfg
}

// bucketName prefixes base with scope — the install-isolation boundary this
// backend carries by bucket name, where kube carries it by namespace (design
// D-2 of state-store-generic-contract: "scope fixed at construction").
func bucketName(scope, base string) string {
	if scope == "" {
		return base
	}
	return scope + "_" + base
}

// kvStreamName is the stream name NATS itself gives a KV bucket's backing
// stream ("KV_<bucket>", nats.go's own kvBucketNamePre convention) — the one
// place this backend reaches past the KeyValue handle to the raw stream, for
// List's own fence (collection.go's latestSeq) and Watch's ordered consumer
// (rawwatch.go).
func kvStreamName(bucket string) string { return "KV_" + bucket }

// Backend is the nats backend as the manager wires it: the closed inventory
// over one Conn, every bucket and the object store created with the
// configured replica count, and the expiry sweeps the modules' own expiring
// collections need running beside the manager — the nats analogue of kube.Backend.
type Backend struct {
	// Stores is the inventory, every field implemented by this backend.
	Stores state.Stores

	conn  *Conn
	scope string

	// The concrete handles the one-time import (import.go) needs beyond
	// what the state.Stores interface exposes: the raw adapterstate bucket
	// the marker lives in, and typed access to each collection's own
	// raw-envelope write path.
	adapterStateKV jetstream.KeyValue
	conversations  *collection[state.ConversationRecord]
	adapterState   *collection[string]
	runsKV         jetstream.KeyValue
	runsMirrorStop func() // ends the runs items mirror's watch

	// Retired names the legacy buckets this open removed, for the manager to log.
	Retired    []string
	blobsStore jetstream.ObjectStore
	iconsStore jetstream.ObjectStore

	sweeps []interface{ Run(context.Context) }
	// stops end the mirror watch of each collection a module opened beside the
	// inventory (OpenCollection), so Close reaches them too.
	stops []func()
	cfg   openConfig

	// owned removes what a conversation owns outside its record (cascade.go).
	owned *children
}

// OpenStores bootstraps every bucket and the object store of the closed
// inventory, scoped by scope, and opens every field of state.Stores over
// them. The sweep is not started: Run does that, once the caller has
// somewhere to run it (mirroring kube.OpenStores).
func OpenStores(ctx context.Context, conn *Conn, scope string, opts ...Option) (_ *Backend, err error) {
	cfg := newOpenConfig(opts)
	replicas := conn.cfg.replicas()
	b := &Backend{conn: conn, scope: scope, cfg: cfg}

	// Each bucket's mirror starts its watch the moment its collection is built.
	// A later bucket failing must not leave the earlier ones running: a caller
	// that retries would pile up one set per attempt.
	var stops []func()
	defer func() {
		if err != nil {
			for _, stop := range stops {
				stop()
			}
		}
	}()

	convKV, convBucket, err := b.bootstrapKV(ctx, bucketConversations, replicas)
	if err != nil {
		return nil, err
	}
	conversations := newCollection[state.ConversationRecord](conn.js, convKV, convBucket, kvStreamName(convBucket), ConversationsLayout())
	stops = append(stops, conversations.mirror.stop)

	runsKV, runsBucket, err := b.bootstrapKV(ctx, bucketRuns, replicas)
	if err != nil {
		return nil, err
	}
	runsAppended, err := newAppended[state.ConversationRecord, state.Run](
		conversations, func(r *state.ConversationRecord) state.Key { return state.Key(r.Name) },
		conn.js, runsKV, runsBucket, state.StoreDeclarations.Runs,
	)
	if err != nil {
		return nil, err
	}

	runsAppended.limit = state.RunHistoryLimit
	stops = append(stops, runsAppended.items.stop)

	adapterStateKV, adapterStateBucket, err := b.bootstrapKV(ctx, bucketAdapterState, replicas)
	if err != nil {
		return nil, err
	}
	adapterState := newCollection[string](conn.js, adapterStateKV, adapterStateBucket, kvStreamName(adapterStateBucket), AdapterStateLayout())
	stops = append(stops, adapterState.mirror.stop)

	blobsBucket := bucketName(scope, objectStoreBlobs)
	blobsStore, err := conn.js.CreateOrUpdateObjectStore(ctx, jetstream.ObjectStoreConfig{
		Bucket: blobsBucket, Replicas: replicas})
	if err != nil {
		return nil, fmt.Errorf("nats: bootstrap object store %q: %w", blobsBucket, err)
	}
	if err := leaderReadsOnly(ctx, conn.js, objectStreamName(blobsBucket)); err != nil {
		return nil, fmt.Errorf("nats: object store %q direct reads: %w", blobsBucket, err)
	}
	if blobsStore, err = conn.js.ObjectStore(ctx, blobsBucket); err != nil {
		return nil, fmt.Errorf("nats: open object store %q: %w", blobsBucket, err)
	}

	iconsBucket := bucketName(scope, objectStoreIcons)
	iconsStore, err := conn.js.CreateOrUpdateObjectStore(ctx, jetstream.ObjectStoreConfig{
		Bucket: iconsBucket, Replicas: replicas})
	if err != nil {
		return nil, fmt.Errorf("nats: bootstrap object store %q: %w", iconsBucket, err)
	}
	if err := leaderReadsOnly(ctx, conn.js, objectStreamName(iconsBucket)); err != nil {
		return nil, fmt.Errorf("nats: object store %q direct reads: %w", iconsBucket, err)
	}
	if iconsStore, err = conn.js.ObjectStore(ctx, iconsBucket); err != nil {
		return nil, fmt.Errorf("nats: open object store %q: %w", iconsBucket, err)
	}

	b.Stores = state.Stores{
		Conversations: conversations,
		Runs:          runsAppended,
		AdapterState:  adapterState,
		Blobs:         newBlobs(blobsStore),
		Icons:         newIconLibrary(iconsStore),
	}
	b.adapterStateKV, b.conversations, b.adapterState = adapterStateKV, conversations, adapterState
	b.runsKV, b.blobsStore, b.iconsStore = runsKV, blobsStore, iconsStore
	b.runsMirrorStop = runsAppended.items.stop
	owned := &children{conversations: conversations, runsKV: runsKV, runs: runsAppended, runLimit: runsAppended.limit, blobs: blobsStore, now: time.Now}
	b.owned = owned
	conversations.onRemoved = owned.removed
	b.sweeps = []interface{ Run(context.Context) }{sweepEvery{owned, cfg.orphanInterval}}
	// Best effort: a bucket that could not be removed now is removed on the next
	// open, and must never keep the stores from opening.
	b.Retired, _ = b.retireLegacyBuckets(ctx)
	return b, nil
}

// bucketHistory is every bucket's per-key history depth, the NATS server's
// own ceiling (KeyValueConfig.History: "Max is 64"). A KV bucket enforces
// this as MaxMsgsPerSubject on its backing stream, so History: 1 would
// PURGE a key's own earlier revisions the instant a newer one lands — not
// merely stop serving them — and Watch's resumable ordered consumer
// (rawwatch.go) replays exactly those revisions to close a gap across a
// disconnect (design D-2's "no gap"). The ceiling bounds, never eliminates,
// how long a resume point may age before it falls outside what the bucket
// still holds; design D-2's bookmark exists for precisely that edge, and a
// resume older than this depth is the same "outage before a loss" the
// manager's storage breaker already answers for an unreachable server.
const bucketHistory = 64

// bootstrapKV creates or opens a scoped KV bucket and returns its scoped
// name alongside the handle.
func (b *Backend) bootstrapKV(ctx context.Context, base string, replicas int) (jetstream.KeyValue, string, error) {
	name := bucketName(b.scope, base)
	kv, err := b.conn.js.CreateOrUpdateKeyValue(ctx, jetstream.KeyValueConfig{Bucket: name, Replicas: replicas, History: bucketHistory})
	if err != nil {
		return nil, "", fmt.Errorf("nats: bootstrap bucket %q: %w", name, err)
	}
	if err := leaderReadsOnly(ctx, b.conn.js, kvStreamName(name)); err != nil {
		return nil, "", fmt.Errorf("nats: bucket %q direct reads: %w", name, err)
	}
	// Reopen so the handle reads the stream's settings as they are now.
	kv, err = b.conn.js.KeyValue(ctx, name)
	if err != nil {
		return nil, "", fmt.Errorf("nats: open bucket %q: %w", name, err)
	}
	return kv, name, nil
}

// Run runs every expiry sweep until ctx is done.
func (b *Backend) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, s := range b.sweeps {
		wg.Add(1)
		s := s
		go func() {
			defer wg.Done()
			s.Run(ctx)
		}()
	}
	wg.Wait()
}

// Close ends every collection's background mirror watch. Not part of
// production's lifecycle (a Backend lives for the manager's whole life) —
// a test opening many isolated instances calls it to avoid leaking one
// goroutine and subscription per scenario.
func (b *Backend) Close() {
	b.conversations.mirror.stop()
	b.adapterState.mirror.stop()
	b.runsMirrorStop()
	for _, stop := range b.stops {
		stop()
	}
}

// DefaultOrphanSweepInterval is how often the orphan sweep looks for runs and
// blobs whose conversation is gone.
const DefaultOrphanSweepInterval = 5 * time.Minute

// WithOrphanSweepInterval overrides the orphan sweep's period, for a test that
// cannot wait minutes.
func WithOrphanSweepInterval(d time.Duration) Option {
	return func(c *openConfig) { c.orphanInterval = d }
}

// sweepEvery adapts children's interval-taking Run to the one-argument shape
// Backend.Run starts.
type sweepEvery struct {
	c        *children
	interval time.Duration
}

func (s sweepEvery) Run(ctx context.Context) { s.c.Run(ctx, s.interval) }

// OpenStoresWhenReady is OpenStores that waits for the server instead of
// failing on the first refusal: a JetStream cluster that has not yet formed a
// quorum cannot place a replicated bucket, and the manager that gives up and
// exits turns a few seconds of startup into a crash loop. It retries every
// interval until ctx ends, then returns the last refusal.
func OpenStoresWhenReady(ctx context.Context, conn *Conn, scope string, interval time.Duration, opts ...Option) (*Backend, error) {
	if interval <= 0 {
		interval = DefaultOpenRetryInterval
	}
	attemptTimeout := newOpenConfig(opts).attemptTimeout
	for {
		// A request the server never answers waits for its whole context, so an
		// attempt is bounded on its own. The context ends with the attempt and
		// the opened backend keeps nothing of it.
		actx, cancel := context.WithTimeout(ctx, attemptTimeout)
		b, err := OpenStores(actx, conn, scope, opts...)
		cancel()
		if err == nil {
			return b, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w (last attempt: %v)", ctx.Err(), err)
		case <-time.After(interval):
		}
	}
}

// DefaultOpenAttemptTimeout bounds one attempt to bootstrap the buckets. Long
// enough for a placement on a healthy cluster, short enough that a request the
// server dropped is asked again well inside the manager's startup budget.
const DefaultOpenAttemptTimeout = 15 * time.Second

// DefaultOpenRetryInterval is how long OpenStoresWhenReady waits between attempts.
const DefaultOpenRetryInterval = 3 * time.Second

// OpenCollection opens a collection a module owns, over its own bucket named
// base, from the module's own layout (manager-modulith design D6): the
// per-kind opener beside OpenStores' closed inventory, symmetric to
// kube.Open. Its mirror ends with the backend's Close.
func OpenCollection[T any](ctx context.Context, b *Backend, base string, l Layout[T]) (state.Collection[T], error) {
	c, err := openKind(ctx, b, base, l)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// OpenExpiring is OpenCollection for a kind whose declaration carries an
// expiry. Its sweep runs with the backend's Run.
func OpenExpiring[T any](ctx context.Context, b *Backend, base string, l Layout[T]) (state.Expiring[T], error) {
	c, err := openKind(ctx, b, base, l)
	if err != nil {
		return nil, err
	}
	e, err := newExpiring(c, b.cfg.sweepInterval)
	if err != nil {
		c.mirror.stop()
		return nil, err
	}
	b.sweeps = append(b.sweeps, e)
	return e, nil
}

func openKind[T any](ctx context.Context, b *Backend, base string, l Layout[T]) (*collection[T], error) {
	kv, bucket, err := b.bootstrapKV(ctx, base, b.conn.cfg.replicas())
	if err != nil {
		return nil, err
	}
	c := newCollection[T](b.conn.js, kv, bucket, kvStreamName(bucket), l)
	b.stops = append(b.stops, c.mirror.stop)
	return c, nil
}
