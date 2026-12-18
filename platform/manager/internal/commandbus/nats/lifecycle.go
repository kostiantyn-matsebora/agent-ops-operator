package nats

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/nats-io/nuid"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/entrylog"
)

const maxWriteAttempts = 8

// takeRecordRetries and takeRecordRetryDelay bound take's in-process wait for
// Submit's own record write (see take's own comment on that race). 10×20ms
// matches the 200ms a NACK would otherwise have cost, without round-tripping
// through the broker.
const (
	takeRecordRetries    = 10
	takeRecordRetryDelay = 20 * time.Millisecond
)

// maxDeliverOf translates a declaration's Attempts into the JetStream
// consumer's own MaxDeliver: -1, NATS' own "no limit" sentinel, for the
// conversation input family's unbounded zero (Policy.Attempts' own
// zero-means-no-limit convention), otherwise the attempt count itself.
func maxDeliverOf(attempts int) int {
	if attempts <= 0 {
		return -1
	}
	return attempts
}

// Submit durably accepts a request: the message is stored in the stream, then
// the task's record is written, and the call returns. It reads nothing from any
// consumer, so no consumer's view can hold it up. A command id that is already
// queued, running, retrying, parked or recently succeeded returns the task it
// already has.
func (b *Bus) Submit(ctx context.Context, req commandbus.SubmitRequest) (commandbus.Task, error) {
	if req.CommandID == "" || req.Key == "" {
		return commandbus.Task{}, fmt.Errorf("%w: CommandID and Key are both required", commandbus.ErrInvalidRequest)
	}
	decl, err := b.decl(req.Queue, req.Kind)
	if err != nil {
		return commandbus.Task{}, err
	}
	rk := taskKey(req.Queue, req.Kind, req.CommandID)
	for i := 0; i < maxWriteAttempts; i++ {
		now := time.Now()
		cur, rev, err := b.getDoc(ctx, rk)
		if err != nil {
			return commandbus.Task{}, err
		}
		if cur != nil {
			if t := b.viewOf(cur.Task, now); t.Suppresses(now, decl.Policy.DedupWindow) {
				return t, nil
			}
		}
		if cur != nil {
			if old := b.viewOf(cur.Task, now); old.State == commandbus.StateDead || old.State == commandbus.StateExpired {
				arch := *cur
				arch.Task = old
				if _, err := b.putDoc(ctx, archiveKey(old.UID), arch, 0); err != nil && !errors.Is(err, errConflict) {
					return commandbus.Task{}, err
				}
			}
		}
		uid := newUID(rk)
		m := message.NewMessage(uid, req.Payload)
		m.SetContext(ctx)
		m.Metadata.Set(KeyMetadata, string(req.Key))
		m.Metadata.Set(metaUID, uid)
		seq, err := b.pub.PublishSeq(string(req.Queue), m)
		if err != nil {
			return commandbus.Task{}, err
		}
		doc := taskDoc{Seq: seq, Task: commandbus.Task{
			UID: uid, CommandID: req.CommandID, Queue: req.Queue, Kind: req.Kind, Key: req.Key,
			Payload: req.Payload, InvocationID: req.InvocationID, State: commandbus.StateQueued,
			MaxAttempts: decl.Policy.Attempts, SubmittedAt: now, UpdatedAt: now,
		}}
		if _, err := b.putDoc(ctx, rk, doc, rev); err != nil {
			if errors.Is(err, errConflict) {
				continue // another submitter won; read what it wrote
			}
			return commandbus.Task{}, err
		}
		return doc.Task, nil
	}
	return commandbus.Task{}, fmt.Errorf("commandbus/nats: submit %q: the record kept changing", req.CommandID)
}

// Claim blocks until a task of the queue may be handed out, then returns it
// with its lease.
//
// On a regular queue or a sequential convoy the message comes from the
// broker, which keeps one message of a key in flight and redelivers one nobody
// answers. On a hand-over queue the claim is made against the task records.
func (b *Bus) Claim(ctx context.Context, queue commandbus.Queue, consumerID string) (commandbus.Task, error) {
	if b.handover(queue) {
		return b.claimHandover(ctx, queue, consumerID)
	}
	ch, err := b.feedFor(queue)
	if err != nil {
		return commandbus.Task{}, err
	}
	for {
		select {
		case <-ctx.Done():
			return commandbus.Task{}, fmt.Errorf("commandbus/nats: claim on %q canceled: %w", queue, ctx.Err())
		case <-b.ctx.Done():
			return commandbus.Task{}, errors.New("commandbus/nats: the bus is closed")
		case m, ok := <-ch:
			if !ok {
				return commandbus.Task{}, errors.New("commandbus/nats: the queue feed ended")
			}
			if t, ok, err := b.take(ctx, m, consumerID); err != nil {
				return commandbus.Task{}, err
			} else if ok {
				return t, nil
			}
		}
	}
}

// feedFor opens, once per queue and process, the subscription Claim reads.
func (b *Bus) feedFor(queue commandbus.Queue) (<-chan *message.Message, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ch, ok := b.feeds[queue]; ok {
		return ch, nil
	}
	decl, err := b.decl(queue, commandbus.KindDefault)
	if err != nil {
		return nil, err
	}
	sub := newSubscriber(b.pubsubConfig(), b.cfg.concurrency)
	sub.ackWait = b.cfg.leaseDuration
	sub.maxDeliver = maxDeliverOf(decl.Policy.Attempts)
	sub.renew = false
	ch, err := sub.Subscribe(b.ctx, string(queue))
	if err != nil {
		return nil, err
	}
	b.subs = append(b.subs, sub)
	b.feeds[queue] = ch
	return ch, nil
}

// claimKeyFetchWait bounds one pull Fetch inside ClaimKey. Fetch itself takes
// no context, so this is the only knob keeping a canceled ctx from waiting
// out a long poll with nothing delivered — short enough that ClaimKey's own
// loop notices ctx.Done() promptly, long enough not to hammer the broker with
// empty pulls while a key sits idle.
const claimKeyFetchWait = 5 * time.Second

// ClaimKey blocks until a task of key on queue is claimable, or ctx is done,
// attaching ONLY that key's convoy queue (design
// conversation-inputs-on-convoy-queues, D3) — never Claim's feedFor, which
// subscribes to every key of the queue and keeps that subscription for the
// life of the process. feedFor is right for a whole-queue Claim and wrong
// here: a long-lived per-key consumer for every key a convoy queue was EVER
// given to is exactly the "deleted conversations leak" cost design D3
// rejected naming a convoy queue by a Queue of its own for (Option B). So
// each call attaches transiently instead: one bounded pull Fetch against the
// key's own durable consumer (the same one attachConvoy would build for a
// push subscription), and the attachment goes away when the call returns.
// `GET /work`'s long poll calls this repeatedly; it must never leak a
// goroutine or a consumer per call.
func (b *Bus) ClaimKey(ctx context.Context, queue commandbus.Queue, key commandbus.Key, consumerID string) (commandbus.Task, error) {
	if b.handover(queue) {
		return commandbus.Task{}, fmt.Errorf("%w: queue %q is a hand-over queue, claimed only through Acknowledge", commandbus.ErrInvalidRequest, queue)
	}
	decl, err := b.decl(queue, commandbus.KindDefault)
	if err != nil {
		return commandbus.Task{}, err
	}
	for {
		cons, err := b.attachKeyConsumer(ctx, queue, key, decl)
		if err != nil {
			return commandbus.Task{}, err
		}
		t, ok, err := b.fetchOne(ctx, cons, consumerID)
		if err != nil {
			return commandbus.Task{}, err
		}
		if ok {
			return t, nil
		}
		if err := ctx.Err(); err != nil {
			return commandbus.Task{}, fmt.Errorf("commandbus/nats: claim on %q key %q canceled: %w", queue, key, err)
		}
	}
}

// attachKeyConsumer ensures key's convoy queue exists and attaches the same
// durable, one-in-flight consumer config attachConvoy builds for a push
// subscription — the one difference is that ClaimKey never keeps the
// attachment past one call.
func (b *Bus) attachKeyConsumer(ctx context.Context, queue commandbus.Queue, key commandbus.Key, decl commandbus.Declaration) (jetstream.Consumer, error) {
	cv, err := b.convoys.Ensure(ctx, queue, key, time.Now())
	if err != nil {
		return nil, err
	}
	cons, err := b.js.CreateOrUpdateConsumer(ctx, b.stream, jetstream.ConsumerConfig{
		Durable: cv.Consumer, FilterSubject: cv.Subject, AckPolicy: jetstream.AckExplicitPolicy,
		AckWait: b.cfg.leaseDuration, MaxDeliver: maxDeliverOf(decl.Policy.Attempts),
		MaxAckPending: 1, // the sequential convoy: one message of the key in flight
	})
	if err != nil {
		return nil, fmt.Errorf("commandbus/nats: attach key %q of %q: %w", key, queue, err)
	}
	return cons, nil
}

// fetchOne pulls at most one message and turns it into a claim through take,
// the same conversion a push-consumed message goes through. ok is false, with
// no error, on an empty pull (nothing published, or MaxAckPending=1 already
// held): the caller's loop tries again until ctx ends.
func (b *Bus) fetchOne(ctx context.Context, cons jetstream.Consumer, holder string) (commandbus.Task, bool, error) {
	batch, err := cons.Fetch(1, jetstream.FetchMaxWait(fetchWaitFor(ctx)))
	if err != nil {
		return commandbus.Task{}, false, fmt.Errorf("commandbus/nats: fetch: %w", err)
	}
	select {
	case m, ok := <-batch.Messages():
		if !ok {
			if err := batch.Error(); err != nil {
				return commandbus.Task{}, false, fmt.Errorf("commandbus/nats: fetch: %w", err)
			}
			return commandbus.Task{}, false, nil
		}
		t, claimed, err := b.takeFetched(ctx, m, holder)
		if claimed && ctx.Err() != nil {
			// The caller left between the broker handing the message over and
			// this claim completing. Nobody will ever settle it, so it goes
			// straight back instead of waiting out a lease.
			b.releaseAbandoned(t)
			return commandbus.Task{}, false, nil
		}
		return t, claimed, err
	case <-ctx.Done():
		// The caller left, but its pull is still open on the broker for up to
		// claimKeyFetchWait. A message that lands on it now has no reader, and
		// with one message in flight per key it would block the key for the
		// whole lease. Give back whatever arrives until the pull closes.
		go drainAbandoned(batch)
		return commandbus.Task{}, false, nil
	}
}

// fetchWaitFor bounds the broker-side pull's own lifetime by ctx's own
// remaining deadline, capped at claimKeyFetchWait. Without this, a caller
// whose own ctx is shorter than claimKeyFetchWait (GET /work's long poll
// always is: wait is caller-supplied, often 1s) leaves its pull registered
// at the broker for up to claimKeyFetchWait after giving up. A repeated
// short poll then stacks several such abandoned pulls against the same
// MaxAckPending:1 consumer, and a vanished holder's redelivered message can
// bounce among them (each is drained with an immediate, undelayed Nak) for
// far longer than its lease, instead of ever reaching the next live poll.
func fetchWaitFor(ctx context.Context) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return claimKeyFetchWait
	}
	if remaining := time.Until(deadline); remaining < claimKeyFetchWait {
		if remaining <= 0 {
			return time.Millisecond
		}
		return remaining
	}
	return claimKeyFetchWait
}

// drainAbandoned returns to the broker every message an abandoned pull
// receives before it closes, so the next pull of the key can take it at once.
func drainAbandoned(batch jetstream.MessageBatch) {
	for m := range batch.Messages() {
		_ = m.Nak()
	}
}

// releaseAbandoned returns a claim whose caller left before it could use it.
// The task goes back to waiting with no delay and keeps its attempt number, so
// an abandoned pull is not counted against the family's attempt ceiling beyond
// the delivery the broker already counted.
func (b *Bus) releaseAbandoned(t commandbus.Task) {
	if t.Lease == nil {
		return
	}
	_ = b.answer(b.ctx, t.UID, t.Lease.Token, func(t commandbus.Task, _ commandbus.Declaration, now time.Time) (commandbus.Task, reply) {
		t.State, t.NotBefore, t.Lease, t.UpdatedAt = commandbus.StateRetrying, now, nil, now
		return t, reply{}
	})
}

// takeFetched turns one pull-fetched jetstream.Msg into the same
// *message.Message shape consume's push callback builds, so it can go through
// the one shared take helper rather than a second copy of its doc/retry/dead
// checks. take only ever Acks, Nacks or holds a *watermill* message — it never
// talks to the broker directly — so a settle goroutine (the same one
// consume's callback spawns for a push subscription) is started first to
// forward whichever of those take decides onto the real jetstream.Msg.
func (b *Bus) takeFetched(ctx context.Context, js jetstream.Msg, holder string) (commandbus.Task, bool, error) {
	m := message.NewMessage(js.Headers().Get(msgIDHeader), js.Data())
	for k, v := range js.Headers() {
		if len(k) > len(metaPrefix) && k[:len(metaPrefix)] == metaPrefix && len(v) > 0 {
			m.Metadata.Set(k[len(metaPrefix):], v[0])
		}
	}
	m.Metadata.Set(metaReply, js.Reply())
	if md, err := js.Metadata(); err == nil {
		m.Metadata.Set(metaAttempt, strconv.FormatUint(md.NumDelivered, 10))
	}
	m.SetContext(ctx)

	sub := newSubscriber(b.pubsubConfig(), 1)
	sub.ackWait, sub.renew = b.cfg.leaseDuration, false
	// The forwarder runs on the bus's own context, never ctx: a successful
	// claim's eventual Settle or Fail can arrive long after this one
	// ClaimKey call returns, exactly like consume's own long-lived
	// subscription context for a push subscription.
	//nolint:contextcheck // deliberately not ctx — see the comment above
	go sub.settle(b.ctx, js, m)

	return b.take(ctx, m, holder)
}

// take turns one delivered message into a claim, or answers the broker so it
// moves on: a message of a task that is no longer waiting is acknowledged and
// dropped.
func (b *Bus) take(ctx context.Context, m *message.Message, holder string) (commandbus.Task, bool, error) {
	uid := m.Metadata.Get(metaUID)
	rk, ok := keyOfUID(uid)
	if !ok {
		m.Ack()
		return commandbus.Task{}, false, nil
	}
	doc, rev, err := b.getDoc(ctx, rk)
	if err != nil {
		b.nack(m, 500*time.Millisecond)
		return commandbus.Task{}, false, nil
	}
	// Submit publishes the message, THEN writes the task record (its own doc
	// comment: the record needs the publish's own stream sequence) — a
	// consumer already attached and idle can win that race and see the
	// message before the record exists. Wait it out IN PROCESS rather than
	// NACKing straight back to the broker: a NACK's resulting redelivery
	// bumps the message's own NumDelivered, which attemptOf trusts as the
	// task's own Attempt count, so bouncing a race nothing ever actually
	// attempted would misreport the first real attempt as a retried one.
	for i := 0; doc == nil && i < takeRecordRetries; i++ {
		select {
		case <-ctx.Done():
			b.nack(m, 200*time.Millisecond)
			return commandbus.Task{}, false, nil
		case <-time.After(takeRecordRetryDelay):
		}
		if doc, rev, err = b.getDoc(ctx, rk); err != nil {
			b.nack(m, 500*time.Millisecond)
			return commandbus.Task{}, false, nil
		}
	}
	if doc == nil { // the record genuinely never landed: let the broker redeliver
		b.nack(m, 200*time.Millisecond)
		return commandbus.Task{}, false, nil
	}
	if doc.Task.UID != uid {
		m.Ack() // superseded or orphaned
		return commandbus.Task{}, false, nil
	}
	now := time.Now()
	t := b.viewOf(doc.Task, now)
	switch {
	case t.State == commandbus.StateDead && doc.Task.State != commandbus.StateDead:
		doc.Task = t // a lease that lapsed with its attempts spent: make it a fact
		_, _ = b.putDoc(ctx, rk, *doc, rev)
		m.Ack()
		return commandbus.Task{}, false, nil
	case t.State.Settled():
		m.Ack()
		return commandbus.Task{}, false, nil
	case t.State == commandbus.StateRetrying && t.NotBefore.After(now):
		b.nack(m, t.NotBefore.Sub(now))
		return commandbus.Task{}, false, nil
	case t.State == commandbus.StateRunning:
		b.nack(m, time.Second) // held elsewhere, and its lease still holds
		return commandbus.Task{}, false, nil
	}
	token := m.Metadata.Get(metaReply)
	t.State, t.NotBefore, t.UpdatedAt = commandbus.StateRunning, time.Time{}, now
	t.Attempt = attemptOf(m, doc.Task.Attempt)
	t.Lease = &commandbus.Lease{Token: token, Holder: holder, Until: now.Add(b.cfg.leaseDuration)}
	doc.Task = t
	if _, err := b.putDoc(ctx, rk, *doc, rev); err != nil {
		if errors.Is(err, errConflict) {
			b.nack(m, 100*time.Millisecond)
			return commandbus.Task{}, false, nil
		}
		b.nack(m, time.Second)
		return commandbus.Task{}, false, err
	}
	b.mu.Lock()
	b.held[token] = m
	b.mu.Unlock()
	return t, true, nil
}

func attemptOf(m *message.Message, prior int) int {
	var n int
	if _, err := fmt.Sscanf(m.Metadata.Get(metaAttempt), "%d", &n); err == nil && n > prior {
		return n
	}
	return prior + 1
}

func (b *Bus) nack(m *message.Message, delay time.Duration) {
	m.Metadata.Set(metaNakDelay, delay.String())
	m.Nack()
}

// Settle marks a task succeeded. The token must be the task's live lease; a
// lease that lapsed, or a task already settled, is ErrLeaseLost, which a caller
// treats as success: at-least-once delivery handed over work already done.
func (b *Bus) Settle(ctx context.Context, taskUID, leaseToken string) error {
	return b.answer(ctx, taskUID, leaseToken, func(t commandbus.Task, decl commandbus.Declaration, now time.Time) (commandbus.Task, reply) {
		t.State, t.SucceededAt, t.Lease, t.UpdatedAt = commandbus.StateSucceeded, now, nil, now
		return t, reply{ack: true}
	})
}

// Fail records one failed attempt. Retryability comes from the code: a
// retryable one with attempts left waits out its backoff and is delivered
// again, anything else, or attempts spent, ends the task dead.
func (b *Bus) Fail(ctx context.Context, taskUID, leaseToken string, code commandbus.ErrorCode, detail string) error {
	return b.fail(ctx, taskUID, leaseToken, entrylog.Failing{Code: commandbus.ParseErrorCode(string(code)), Detail: detail, Wait: entrylog.Backoff})
}

// Release is Fail for a holder known to be gone: the task is claimable again at
// once, with the attempt it made still counted.
func (b *Bus) Release(ctx context.Context, taskUID, leaseToken, detail string) error {
	return b.fail(ctx, taskUID, leaseToken, entrylog.Failing{Code: commandbus.CodeUnavailable, Detail: detail, Wait: noBackoff})
}

// LeaseDuration reports how long a claim's lease runs before it lapses unrenewed.
func (b *Bus) LeaseDuration() time.Duration { return b.cfg.leaseDuration }

// noBackoff waits for nothing, for a failure that needs no room to recover.
func noBackoff(commandbus.Backoff, int) time.Duration { return 0 }

func (b *Bus) fail(ctx context.Context, taskUID, leaseToken string, f entrylog.Failing) error {
	code, detail, wait := f.Code, f.Detail, f.Wait
	return b.answer(ctx, taskUID, leaseToken, func(t commandbus.Task, decl commandbus.Declaration, now time.Time) (commandbus.Task, reply) {
		t.Code, t.Detail, t.Lease, t.UpdatedAt = code, detail, nil, now
		if code.Retryable() && decl.Policy.DeliveryTTL <= 0 && (t.MaxAttempts <= 0 || t.Attempt < t.MaxAttempts) {
			delay := wait(decl.Policy.Backoff, t.Attempt)
			t.State, t.NotBefore = commandbus.StateRetrying, now.Add(delay)
			return t, reply{delay: delay}
		}
		t.State, t.DeadAt, t.ParkedUntil = commandbus.StateDead, now, now.Add(decl.Policy.ParkCoolOff)
		return t, reply{term: true}
	})
}

// reply is what the broker is told about the message: acknowledged, delivered
// again after a delay, or never again.
type reply struct {
	ack, term bool
	delay     time.Duration
}

func (b *Bus) answer(ctx context.Context, uid, token string, next func(commandbus.Task, commandbus.Declaration, time.Time) (commandbus.Task, reply)) error {
	rk, ok := keyOfUID(uid)
	if !ok {
		return commandbus.ErrNotFound
	}
	for i := 0; i < maxWriteAttempts; i++ {
		doc, rev, err := b.getDoc(ctx, rk)
		if err != nil {
			return err
		}
		if doc == nil || doc.Task.UID != uid {
			return commandbus.ErrNotFound
		}
		now := time.Now()
		t := b.viewOf(doc.Task, now)
		if t.State != commandbus.StateRunning || t.Lease == nil || t.Lease.Token != token {
			return commandbus.ErrLeaseLost
		}
		decl, _ := commandbus.Resolve(b.cfg.inventory, t.Queue, t.Kind)
		out, rep := next(t, decl, now)
		doc.Task = out
		if _, err := b.putDoc(ctx, rk, *doc, rev); err != nil {
			if errors.Is(err, errConflict) {
				continue
			}
			return err
		}
		b.release(token, rep, *doc)
		return nil
	}
	return commandbus.ErrLeaseLost
}

// release tells the broker how the held message went, and drops the message of
// a hand-over task, which no consumer would ever acknowledge.
func (b *Bus) release(token string, rep reply, doc taskDoc) {
	if b.handover(doc.Task.Queue) {
		_ = b.deleteMessage(doc.Seq)
		return
	}
	b.mu.Lock()
	m := b.held[token]
	delete(b.held, token)
	b.mu.Unlock()
	if m != nil {
		switch {
		case rep.ack:
			m.Ack()
		case rep.term:
			m.Metadata.Set(metaTerm, "1")
			m.Nack()
		default:
			b.nack(m, rep.delay)
		}
		return
	}
	// Held by another handle or process: answer on the message's own reply
	// subject, which the broker accepts from any connection.
	if !strings.HasPrefix(token, "$JS.ACK.") {
		return
	}
	switch {
	case rep.ack:
		_ = b.nc.Publish(token, []byte("+ACK"))
	case rep.term:
		_ = b.nc.Publish(token, []byte("+TERM"))
	default:
		_ = b.nc.Publish(token, []byte(fmt.Sprintf(`-NAK {"delay":%d}`, rep.delay.Nanoseconds())))
	}
}

func (b *Bus) deleteMessage(seq uint64) error {
	s, err := b.js.Stream(b.ctx, b.stream)
	if err != nil {
		return err
	}
	return s.DeleteMsg(b.ctx, seq)
}

// claimHandover hands the oldest waiting task of a hand-over queue to a holder
// in this process, blocking until there is one. The task is the holder's for
// the queue's delivery TTL and is never offered again.
func (b *Bus) claimHandover(ctx context.Context, queue commandbus.Queue, holder string) (commandbus.Task, error) {
	for {
		wake := b.mirror.waiter()
		for _, c := range b.eligible(queue, time.Now(), 16) {
			if t, err := b.holdHandover(ctx, c, holder); err == nil {
				return t, nil
			} else if !errors.Is(err, errConflict) {
				return commandbus.Task{}, err
			}
		}
		select {
		case <-ctx.Done():
			return commandbus.Task{}, fmt.Errorf("commandbus/nats: claim on %q canceled: %w", queue, ctx.Err())
		case <-b.ctx.Done():
			return commandbus.Task{}, errors.New("commandbus/nats: the bus is closed")
		case <-wake:
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (b *Bus) holdHandover(ctx context.Context, c mirrored, holder string) (commandbus.Task, error) {
	decl, _ := commandbus.Resolve(b.cfg.inventory, c.doc.Task.Queue, c.doc.Task.Kind)
	now := time.Now()
	t := c.doc.Task
	t.State, t.Attempt, t.NotBefore, t.UpdatedAt = commandbus.StateRunning, t.Attempt+1, time.Time{}, now
	t.Lease = &commandbus.Lease{Token: "ho." + nuid.Next(), Holder: holder, Until: now.Add(decl.Policy.DeliveryTTL)}
	doc := c.doc
	doc.Task = t
	if _, err := b.putDoc(ctx, c.key, doc, c.rev); err != nil {
		return commandbus.Task{}, err
	}
	return t, nil
}

// Peek lists the tasks of queue a consumer may be handed next, oldest first,
// changing nothing: a hand-over queue's own claim mechanism (Acknowledge), or
// a lease-and-retry queue's (Claim, ClaimKey). eligible carries no hand-over
// logic of its own, so this reads any queue the same way.
func (b *Bus) Peek(ctx context.Context, queue commandbus.Queue, limit int) ([]commandbus.Task, error) {
	if limit <= 0 {
		limit = 1 << 30
	}
	b.fresh(ctx)
	var out []commandbus.Task
	for _, c := range b.eligible(queue, time.Now(), limit) {
		out = append(out, c.doc.Task)
	}
	return out, nil
}

// Acknowledge hands the message of a command id to a holder. It is idempotent
// while the hold lasts, so of several racing acknowledgements one takes the
// message and the others read back its lease. ErrNotFound when the queue has no
// such message, ErrNotOffered when it is not the next of its key.
func (b *Bus) Acknowledge(ctx context.Context, queue commandbus.Queue, id commandbus.CommandID, holder string) (commandbus.Task, error) {
	if !b.handover(queue) {
		return commandbus.Task{}, fmt.Errorf("%w: queue %q is not a hand-over queue", commandbus.ErrInvalidRequest, queue)
	}
	for i := 0; i < maxWriteAttempts; i++ {
		var found *mirrored
		for _, d := range b.cfg.inventory {
			if d.Queue != familyOf(queue) || d.Policy.DeliveryTTL <= 0 {
				continue
			}
			rk := taskKey(queue, d.Kind, id)
			doc, rev, err := b.getDoc(ctx, rk)
			if err != nil {
				return commandbus.Task{}, err
			}
			if doc != nil {
				found = &mirrored{doc: *doc, rev: rev, key: rk}
				break
			}
		}
		if found == nil {
			return commandbus.Task{}, commandbus.ErrNotFound
		}
		now := time.Now()
		t := b.viewOf(found.doc.Task, now)
		if t.State == commandbus.StateRunning && t.Lease != nil {
			return t, nil
		}
		b.fresh(ctx)
		offered := false
		for _, c := range b.eligible(queue, now, 1<<30) {
			if c.key == found.key {
				found.doc.Task = c.doc.Task
				offered = true
				break
			}
		}
		if !offered {
			// Another acknowledgement may have taken it since: read the record
			// itself, and answer with the lease that won.
			if doc, _, err := b.getDoc(ctx, found.key); err == nil && doc != nil {
				if now := b.viewOf(doc.Task, time.Now()); now.State == commandbus.StateRunning && now.Lease != nil {
					return now, nil
				}
			}
			return commandbus.Task{}, fmt.Errorf("%w: %q on %q is %s", commandbus.ErrNotOffered, id, queue, t.State)
		}
		held, err := b.holdHandover(ctx, *found, holder)
		if errors.Is(err, errConflict) {
			continue // someone else changed it: read what they did
		}
		return held, err
	}
	return commandbus.Task{}, fmt.Errorf("%w: %q on %q kept changing", commandbus.ErrNotOffered, id, queue)
}

// Purge discards every not-yet-settled-succeeded task record of key on
// queue, wipes every message still waiting under the key's own convoy
// subject, and tears down the convoy queue itself (design
// conversation-inputs-on-convoy-queues, D5) — deleting a conversation is one
// Key, and this is the only path that may ever remove its queue. A succeeded
// record is left alone: Purge discards work, it never writes a success, so
// touching one would do the opposite of what a resubmit after a purge needs
// — the record's own dedup mark is exactly what must keep working undisturbed
// until the regular sweep retires it on schedule. Purging a key with
// nothing on it is a no-op: Find reports no registry entry, mirror.queueDocs
// finds no record of key, and the subject purge removes zero messages.
func (b *Bus) Purge(ctx context.Context, queue commandbus.Queue, key commandbus.Key) error {
	s, err := b.js.Stream(ctx, b.stream)
	if err != nil {
		return fmt.Errorf("commandbus/nats: purge %q key %q: %w", queue, key, err)
	}
	subject := b.convoys.subjectFor(queue, key)
	if err := s.Purge(ctx, jetstream.WithPurgeSubject(subject)); err != nil {
		return fmt.Errorf("commandbus/nats: purge %q key %q: %w", queue, key, err)
	}
	b.fresh(ctx)
	live := b.liveKeyDocs(queue, key, time.Now())
	for i := range live {
		b.drop(ctx, live[i])
	}
	if cv, ok, err := b.convoys.Find(ctx, queue, key); err == nil && ok {
		b.removeConvoyQueue(ctx, s, cv)
	}
	return nil
}

// liveKeyDocs lists the still-live (not succeeded) records of key on queue,
// in line order, each already updated to its state as of now by viewOf.
// Purge and ListKey share this walk: Purge is about to discard everything it
// finds, ListKey is how a caller sees it first (commandbus.KeyLister).
func (b *Bus) liveKeyDocs(queue commandbus.Queue, key commandbus.Key, now time.Time) []mirrored {
	docs := b.mirror.queueDocs(queue)
	out := make([]mirrored, 0, len(docs))
	for i := range docs {
		if docs[i].doc.Task.Key != key {
			continue
		}
		docs[i].doc.Task = b.viewOf(docs[i].doc.Task, now)
		if docs[i].doc.Task.State == commandbus.StateSucceeded {
			continue
		}
		out = append(out, docs[i])
	}
	return out
}

// ListKey lists every still-live task of key on queue, in line order, the
// same set Purge is about to discard (commandbus.KeyLister).
func (b *Bus) ListKey(ctx context.Context, queue commandbus.Queue, key commandbus.Key) ([]commandbus.Task, error) {
	b.fresh(ctx)
	live := b.liveKeyDocs(queue, key, time.Now())
	out := make([]commandbus.Task, 0, len(live))
	for i := range live {
		out = append(out, live[i].doc.Task)
	}
	return out, nil
}

// Renew extends a held task's lease by one lease duration, for a handler that
// is still working. It tells the broker the message is in progress, so it is
// not delivered to another consumer, and moves the lease in the record. A lease
// that already lapsed, or was taken, is ErrLeaseLost.
func (b *Bus) Renew(ctx context.Context, taskUID, leaseToken string) error {
	rk, ok := keyOfUID(taskUID)
	if !ok {
		return commandbus.ErrNotFound
	}
	for i := 0; i < maxWriteAttempts; i++ {
		err := b.renewOnce(ctx, rk, taskUID, leaseToken)
		if errors.Is(err, errConflict) {
			continue
		}
		return err
	}
	return commandbus.ErrLeaseLost
}

// renewOnce is one read-modify-write attempt of Renew. A lost write race comes
// back as errConflict, for the caller to retry.
func (b *Bus) renewOnce(ctx context.Context, rk, taskUID, leaseToken string) error {
	doc, rev, err := b.getDoc(ctx, rk)
	if err != nil {
		return err
	}
	if doc == nil || doc.Task.UID != taskUID {
		return commandbus.ErrNotFound
	}
	now := time.Now()
	t := b.viewOf(doc.Task, now)
	if t.State != commandbus.StateRunning || t.Lease == nil || t.Lease.Token != leaseToken {
		return commandbus.ErrLeaseLost
	}
	decl, _ := commandbus.Resolve(b.cfg.inventory, t.Queue, t.Kind)
	lease := b.cfg.leaseDuration
	if decl.Policy.DeliveryTTL > 0 {
		lease = decl.Policy.DeliveryTTL
	}
	doc.Task.Lease = &commandbus.Lease{Token: t.Lease.Token, Holder: t.Lease.Holder, Until: now.Add(lease)}
	if _, err := b.putDoc(ctx, rk, *doc, rev); err != nil {
		return err
	}
	if strings.HasPrefix(leaseToken, "$JS.ACK.") {
		_ = b.nc.Publish(leaseToken, []byte("+WPI"))
	}
	return nil
}
