package nats

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

// keyClaimPoll is how long one pull of a key-scoped claim waits at the broker
// before it looks at its context again. A message published meanwhile is
// delivered to the waiting pull at once; this only bounds how late a cancelled
// claim notices.
const keyClaimPoll = time.Second

// retryPause is the wait between two attempts of a claim that could not pull.
const retryPause = 200 * time.Millisecond

// attachTimeout bounds one attach of a key's consumer.
const attachTimeout = 10 * time.Second

var _ command.KeyClaimer = (*Transport)(nil)

// ClaimKey hands out the next message of one key of a convoy queue. It attaches
// only that key's convoy queue, through the same durable consumer every replica
// shares, so the broker's own one-message-in-flight rule is its ordering and no
// other key's message can reach it. It holds no subscription between calls, so
// a conversation that is deleted leaves nothing behind in this process: the
// feed of Claim is one subscription per queue, and the key's own consumer is
// removed by the sweep once it has been idle.
func (b *Transport) ClaimKey(ctx context.Context, queue command.Queue, key command.Key, consumerID string) (command.Task, error) {
	if key == "" {
		return command.Task{}, fmt.Errorf("%w: ClaimKey needs a key", command.ErrInvalidRequest)
	}
	if b.route(string(queue)) != ModeConvoy {
		return command.Task{}, fmt.Errorf("%w: queue %q is not a convoy queue, a claim by key needs one", command.ErrInvalidRequest, queue)
	}
	decl, err := b.decl(queue, command.KindDefault)
	if err != nil {
		return command.Task{}, err
	}
	sub := newSubscriber(b.pubsubConfig(), b.cfg.concurrency)
	sub.ackWait, sub.maxDeliver, sub.renew = b.leaseOf(decl), maxDeliverOf(decl), false
	kc := &keyClaim{b: b, queue: queue, key: key, holder: consumerID, sub: sub}
	for {
		if stopErr := b.claimStopped(ctx, queue); stopErr != nil {
			return command.Task{}, stopErr
		}
		if t, ok, pullErr := kc.pull(ctx); pullErr != nil || ok {
			return t, pullErr
		}
	}
}

// keyClaim is one ClaimKey call: the key it serves and the consumer it pulls
// from, attached on the first pull and again after a failed one.
type keyClaim struct {
	b      *Transport
	queue  command.Queue
	key    command.Key
	holder string
	sub    *Subscriber
	cons   jetstream.Consumer
}

// pull is one wait at the broker for the key's next message. ok is true when a
// message was claimed; false with no error means nothing yet, or a failed pull
// to try again.
func (kc *keyClaim) pull(ctx context.Context) (t command.Task, ok bool, err error) {
	if kc.cons == nil {
		if kc.cons, err = kc.b.attachKey(ctx, kc.queue, kc.key, kc.sub); err != nil {
			// An unreachable broker fails an attach as it fails a pull, so it
			// is tried again after a pause until the claim's context ends.
			kc.retryLater(ctx)
			return command.Task{}, false, nil
		}
	}
	batch, err := kc.cons.Fetch(1, jetstream.FetchMaxWait(pollWait(ctx)))
	if err != nil {
		kc.retryLater(ctx) // the consumer may have been removed meanwhile
		return command.Task{}, false, nil
	}
	if t, ok, err = kc.takeBatch(ctx, batch); err != nil || ok {
		return t, ok, err
	}
	if berr := batch.Error(); berr != nil && !errors.Is(berr, jetstream.ErrNoMessages) {
		kc.retryLater(ctx)
	}
	return command.Task{}, false, nil
}

// retryLater forgets the consumer, so the next pull attaches again, after a
// short pause so an unreachable broker is not asked in a tight loop.
func (kc *keyClaim) retryLater(ctx context.Context) {
	kc.cons = nil
	select {
	case <-ctx.Done():
	case <-kc.b.ctx.Done():
	case <-time.After(retryPause):
	}
}

// takeBatch turns the pulled message into a claim. A message that arrives after
// the claim's context ended is handed straight back to the broker.
func (kc *keyClaim) takeBatch(ctx context.Context, batch jetstream.MessageBatch) (command.Task, bool, error) {
	for js := range batch.Messages() {
		m := watermillMessage(kc.b.ctx, js) //nolint:contextcheck // the answer outlives this claim: it waits for Settle or Fail on the transport's own context
		go kc.sub.settle(kc.b.ctx, js, m)   //nolint:contextcheck // same: the transport's lifetime, not the claim's
		if ctx.Err() != nil {
			kc.b.nack(m, 0)
			return command.Task{}, false, kc.b.claimStopped(ctx, kc.queue)
		}
		if t, ok, err := kc.b.take(ctx, m, kc.holder); err != nil || ok {
			return t, ok, err
		}
	}
	return command.Task{}, false, nil
}

// pollWait is how long the next pull waits at the broker: the poll interval,
// or what is left of the claim's own deadline when that is sooner.
func pollWait(ctx context.Context) time.Duration {
	wait := keyClaimPoll
	if dl, ok := ctx.Deadline(); ok {
		wait = min(wait, max(time.Until(dl), time.Millisecond))
	}
	return wait
}

// claimStopped reports why a claim on queue must end now, or nil.
func (b *Transport) claimStopped(ctx context.Context, queue command.Queue) error {
	select {
	case <-ctx.Done():
		return fmt.Errorf("cqrs-command-nats: claim on %q canceled: %w", queue, ctx.Err())
	case <-b.ctx.Done():
		return errors.New("cqrs-command-nats: the bus is closed")
	default:
		return nil
	}
}

// attachKey makes sure the key's convoy queue exists and returns its shared
// durable consumer, created if it is missing.
func (b *Transport) attachKey(ctx context.Context, queue command.Queue, key command.Key, sub *Subscriber) (jetstream.Consumer, error) {
	cv, err := b.convoys.Ensure(ctx, queue, key, time.Now())
	if err != nil {
		return nil, err
	}
	actx, cancel := context.WithTimeout(ctx, attachTimeout)
	defer cancel()
	cons, err := b.js.CreateOrUpdateConsumer(actx, b.stream, convoyConsumerConfig(cv, sub.ackWait, sub.maxDeliver))
	if err != nil {
		return nil, fmt.Errorf("cqrs-command-nats: attach convoy queue of %q on %q: %w", key, queue, err)
	}
	return cons, nil
}

// Purge discards every unsettled message of one key of a convoy or hand-over
// queue, and removes the key's convoy queue. The messages leave the stream and
// the records leave their bucket with no write that says a task succeeded, so
// nothing counts the purged work as done and its command ids are free again. A
// task of the key that is held is removed with the rest, and its holder's
// Settle reads ErrNotFound. Another key is never touched: the stream is purged
// by the key's own subject.
func (b *Transport) Purge(ctx context.Context, queue command.Queue, key command.Key) error {
	if key == "" {
		return fmt.Errorf("%w: Purge needs a key", command.ErrInvalidRequest)
	}
	if b.route(string(queue)) == ModeRegular {
		return fmt.Errorf("%w: queue %q is a regular queue, its messages share one subject and cannot be purged by key", command.ErrInvalidRequest, queue)
	}
	if !b.declaresQueue(queue) {
		return fmt.Errorf("%w: queue=%q", command.ErrUnknownQueue, queue)
	}
	s, err := b.js.Stream(ctx, b.stream)
	if err != nil {
		return fmt.Errorf("cqrs-command-nats: purge %q on %q: %w", key, queue, err)
	}
	if err = s.Purge(ctx, jetstream.WithPurgeSubject(b.convoys.subjectFor(queue, key))); err != nil {
		return fmt.Errorf("cqrs-command-nats: purge the messages of %q on %q: %w", key, queue, err)
	}
	if removeErr := b.removeConvoy(ctx, s, queue, key); removeErr != nil {
		return removeErr
	}
	return b.purgeRecords(ctx, queue, key)
}

// declaresQueue reports whether the inventory declares queue, of any kind.
func (b *Transport) declaresQueue(queue command.Queue) bool {
	for _, d := range b.cfg.inventory {
		if d.Queue == familyOf(queue) {
			return true
		}
	}
	return false
}

// removeConvoy deletes the registry entry of (queue, key), then its consumer.
// A key with no convoy queue has nothing to remove.
func (b *Transport) removeConvoy(ctx context.Context, s jetstream.Stream, queue command.Queue, key command.Key) error {
	cv, err := b.convoys.get(ctx, registryKey(queue, key))
	if errors.Is(err, jetstream.ErrKeyNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = b.dropConvoy(ctx, s, cv); err != nil {
		return fmt.Errorf("cqrs-command-nats: remove the convoy queue of %q on %q: %w", key, queue, err)
	}
	return nil
}

// dropConvoy removes one convoy queue: its registry entry first, so no claim
// finds it half gone, then its consumer. An entry or consumer already gone is
// not an error. The purge and the idle sweep both end a convoy queue here.
func (b *Transport) dropConvoy(ctx context.Context, s jetstream.Stream, cv Convoy) error {
	if err := b.convoys.Remove(ctx, cv); err != nil && !errors.Is(err, jetstream.ErrKeyNotFound) {
		return fmt.Errorf("remove the registry entry: %w", err)
	}
	if err := s.DeleteConsumer(ctx, cv.Consumer); err != nil && !errors.Is(err, jetstream.ErrConsumerNotFound) {
		return fmt.Errorf("remove the consumer: %w", err)
	}
	return nil
}

// purgeRecords removes the record of every unsettled task of the key, and
// forgets the broker message a replica of this process still holds for one. A
// settled task (a dead letter, a success inside its dedup window) is not
// waiting, so it stays.
func (b *Transport) purgeRecords(ctx context.Context, queue command.Queue, key command.Key) error {
	b.fresh(ctx)
	now := time.Now()
	for _, d := range b.mirror.queueDocs(queue) {
		t := b.viewOf(d.doc.Task, now)
		if d.doc.Task.Key != key || t.State.Settled() {
			continue
		}
		if err := b.bucketOfKey(d.key).kv.Purge(ctx, d.key); err != nil && !errors.Is(err, jetstream.ErrKeyNotFound) {
			return fmt.Errorf("cqrs-command-nats: purge the record of %q: %w", d.doc.Task.UID, err)
		}
		b.mirror.remove(d.key, math.MaxUint64)
		if d.doc.Task.Lease != nil {
			b.mu.Lock()
			delete(b.held, d.doc.Task.Lease.Token)
			b.mu.Unlock()
		}
	}
	return nil
}

var _ command.KeyWaiter = (*Transport)(nil)

// WaitingKey lists up to limit of a key's unsettled messages on queue, oldest
// first, from the task mirror: queued, retrying and the one held under a lease.
// It claims nothing and writes nothing, so it can be asked of any replica.
func (b *Transport) WaitingKey(ctx context.Context, queue command.Queue, key command.Key, limit int) ([]command.Task, error) {
	if key == "" {
		return nil, fmt.Errorf("%w: WaitingKey needs a key", command.ErrInvalidRequest)
	}
	if b.route(string(queue)) == ModeRegular {
		return nil, fmt.Errorf("%w: queue %q is a regular queue, its messages are not scoped by key", command.ErrInvalidRequest, queue)
	}
	b.fresh(ctx)
	now := time.Now()
	var out []command.Task
	for _, d := range b.mirror.queueDocs(queue) {
		if len(out) >= limit {
			break
		}
		if d.doc.Task.Key != key {
			continue
		}
		if t := b.viewOf(d.doc.Task, now); !t.State.Settled() {
			out = append(out, t)
		}
	}
	return out, nil
}
