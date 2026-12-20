package nats

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/nats-io/nuid"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/entrylog"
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

// Submit durably accepts a request: the message is stored in the stream, then
// the task's record is written, and the call returns. It reads nothing from any
// consumer, so no consumer's view can hold it up. A command id that is already
// queued, running, retrying, parked or recently succeeded returns the task it
// already has.
func (b *Transport) Submit(ctx context.Context, req command.SubmitRequest) (command.Task, error) {
	if req.CommandID == "" || req.Key == "" {
		return command.Task{}, fmt.Errorf("%w: CommandID and Key are both required", command.ErrInvalidRequest)
	}
	decl, err := b.decl(req.Queue, req.Kind)
	if err != nil {
		return command.Task{}, err
	}
	rk := taskKey(req.Queue, req.Kind, req.CommandID)
	for i := 0; i < maxWriteAttempts; i++ {
		now := time.Now()
		cur, rev, err := b.getDoc(ctx, rk)
		if err != nil {
			return command.Task{}, err
		}
		if cur != nil {
			if t := b.viewOf(cur.Task, now); t.Suppresses(now, decl.Policy.DedupWindow) {
				return t, nil
			}
		}
		if cur != nil {
			if old := b.viewOf(cur.Task, now); old.State == command.StateDead || old.State == command.StateExpired {
				arch := *cur
				arch.Task = old
				if _, err := b.putDoc(ctx, archiveKey(old.UID), arch, 0); err != nil && !errors.Is(err, errConflict) {
					return command.Task{}, err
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
			return command.Task{}, err
		}
		doc := taskDoc{Seq: seq, Task: command.Task{
			UID: uid, CommandID: req.CommandID, Queue: req.Queue, Kind: req.Kind, Key: req.Key,
			Payload: req.Payload, InvocationID: req.InvocationID, State: command.StateQueued,
			MaxAttempts: decl.Policy.Attempts, SubmittedAt: now, UpdatedAt: now,
		}}
		if _, err := b.putDoc(ctx, rk, doc, rev); err != nil {
			if errors.Is(err, errConflict) {
				continue // another submitter won; read what it wrote
			}
			return command.Task{}, err
		}
		return doc.Task, nil
	}
	return command.Task{}, fmt.Errorf("cqrs-command-nats: submit %q: the record kept changing", req.CommandID)
}

// Claim blocks until a task of the queue may be handed out, then returns it
// with its lease.
//
// On a regular queue or a sequential convoy the message comes from the
// broker, which keeps one message of a key in flight and redelivers one nobody
// answers. On a hand-over queue the claim is made against the task records.
func (b *Transport) Claim(ctx context.Context, queue command.Queue, consumerID string) (command.Task, error) {
	if b.handover(queue) {
		return b.claimHandover(ctx, queue, consumerID)
	}
	ch, err := b.feedFor(queue)
	if err != nil {
		return command.Task{}, err
	}
	for {
		select {
		case <-ctx.Done():
			return command.Task{}, fmt.Errorf("cqrs-command-nats: claim on %q canceled: %w", queue, ctx.Err())
		case <-b.ctx.Done():
			return command.Task{}, errors.New("cqrs-command-nats: the bus is closed")
		case m, ok := <-ch:
			if !ok {
				return command.Task{}, errors.New("cqrs-command-nats: the queue feed ended")
			}
			if t, ok, err := b.take(ctx, m, consumerID); err != nil {
				return command.Task{}, err
			} else if ok {
				return t, nil
			}
		}
	}
}

// feedFor opens, once per queue and process, the subscription Claim reads.
func (b *Transport) feedFor(queue command.Queue) (<-chan *message.Message, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ch, ok := b.feeds[queue]; ok {
		return ch, nil
	}
	decl, err := b.decl(queue, command.KindDefault)
	if err != nil {
		return nil, err
	}
	sub := newSubscriber(b.pubsubConfig(), b.cfg.concurrency)
	sub.ackWait = b.cfg.leaseDuration
	sub.maxDeliver = max(decl.Policy.Attempts, 1)
	sub.renew = false
	ch, err := sub.Subscribe(b.ctx, string(queue))
	if err != nil {
		return nil, err
	}
	b.subs = append(b.subs, sub)
	b.feeds[queue] = ch
	return ch, nil
}

// take turns one delivered message into a claim, or answers the broker so it
// moves on: a message of a task that is no longer waiting is acknowledged and
// dropped.
func (b *Transport) take(ctx context.Context, m *message.Message, holder string) (command.Task, bool, error) {
	uid := m.Metadata.Get(metaUID)
	rk, ok := keyOfUID(uid)
	if !ok {
		m.Ack()
		return command.Task{}, false, nil
	}
	doc, rev, err := b.getDoc(ctx, rk)
	if err != nil {
		b.nack(m, 500*time.Millisecond)
		return command.Task{}, false, nil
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
			return command.Task{}, false, nil
		case <-time.After(takeRecordRetryDelay):
		}
		if doc, rev, err = b.getDoc(ctx, rk); err != nil {
			b.nack(m, 500*time.Millisecond)
			return command.Task{}, false, nil
		}
	}
	if doc == nil { // the record genuinely never landed: let the broker redeliver
		b.nack(m, 200*time.Millisecond)
		return command.Task{}, false, nil
	}
	if doc.Task.UID != uid {
		m.Ack() // superseded or orphaned
		return command.Task{}, false, nil
	}
	now := time.Now()
	t := b.viewOf(doc.Task, now)
	switch {
	case t.State == command.StateDead && doc.Task.State != command.StateDead:
		doc.Task = t // a lease that lapsed with its attempts spent: make it a fact
		_, _ = b.putDoc(ctx, rk, *doc, rev)
		m.Ack()
		return command.Task{}, false, nil
	case t.State.Settled():
		m.Ack()
		return command.Task{}, false, nil
	case t.State == command.StateRetrying && t.NotBefore.After(now):
		b.nack(m, t.NotBefore.Sub(now))
		return command.Task{}, false, nil
	case t.State == command.StateRunning:
		b.nack(m, time.Second) // held elsewhere, and its lease still holds
		return command.Task{}, false, nil
	}
	token := m.Metadata.Get(metaReply)
	t.State, t.NotBefore, t.UpdatedAt = command.StateRunning, time.Time{}, now
	t.Attempt = attemptOf(m, doc.Task.Attempt)
	t.Lease = &command.Lease{Token: token, Holder: holder, Until: now.Add(b.cfg.leaseDuration)}
	doc.Task = t
	if _, err := b.putDoc(ctx, rk, *doc, rev); err != nil {
		if errors.Is(err, errConflict) {
			b.nack(m, 100*time.Millisecond)
			return command.Task{}, false, nil
		}
		b.nack(m, time.Second)
		return command.Task{}, false, err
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

func (b *Transport) nack(m *message.Message, delay time.Duration) {
	m.Metadata.Set(metaNakDelay, delay.String())
	m.Nack()
}

// Settle marks a task succeeded. The token must be the task's live lease; a
// lease that lapsed, or a task already settled, is ErrLeaseLost, which a caller
// treats as success: at-least-once delivery handed over work already done.
func (b *Transport) Settle(ctx context.Context, taskUID, leaseToken string) error {
	return b.answer(ctx, taskUID, leaseToken, func(t command.Task, decl command.Declaration, now time.Time) (command.Task, reply) {
		t.State, t.SucceededAt, t.Lease, t.UpdatedAt = command.StateSucceeded, now, nil, now
		return t, reply{ack: true}
	})
}

// Fail records one failed attempt. Retryability comes from the code: a
// retryable one with attempts left waits out its backoff and is delivered
// again, anything else, or attempts spent, ends the task dead.
func (b *Transport) Fail(ctx context.Context, taskUID, leaseToken string, code command.ErrorCode, detail string) error {
	code = command.ParseErrorCode(string(code))
	return b.answer(ctx, taskUID, leaseToken, func(t command.Task, decl command.Declaration, now time.Time) (command.Task, reply) {
		t.Code, t.Detail, t.Lease, t.UpdatedAt = code, detail, nil, now
		if code.Retryable() && t.Attempt < t.MaxAttempts && decl.Policy.DeliveryTTL <= 0 {
			delay := entrylog.Backoff(decl.Policy.Backoff, t.Attempt)
			t.State, t.NotBefore = command.StateRetrying, now.Add(delay)
			return t, reply{delay: delay}
		}
		t.State, t.DeadAt, t.ParkedUntil = command.StateDead, now, now.Add(decl.Policy.ParkCoolOff)
		return t, reply{term: true}
	})
}

// reply is what the broker is told about the message: acknowledged, delivered
// again after a delay, or never again.
type reply struct {
	ack, term bool
	delay     time.Duration
}

func (b *Transport) answer(ctx context.Context, uid, token string, next func(command.Task, command.Declaration, time.Time) (command.Task, reply)) error {
	rk, ok := keyOfUID(uid)
	if !ok {
		return command.ErrNotFound
	}
	for i := 0; i < maxWriteAttempts; i++ {
		doc, rev, err := b.getDoc(ctx, rk)
		if err != nil {
			return err
		}
		if doc == nil || doc.Task.UID != uid {
			return command.ErrNotFound
		}
		now := time.Now()
		t := b.viewOf(doc.Task, now)
		if t.State != command.StateRunning || t.Lease == nil || t.Lease.Token != token {
			return command.ErrLeaseLost
		}
		decl, _ := command.Resolve(b.cfg.inventory, t.Queue, t.Kind)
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
	return command.ErrLeaseLost
}

// release tells the broker how the held message went, and drops the message of
// a hand-over task, which no consumer would ever acknowledge.
func (b *Transport) release(token string, rep reply, doc taskDoc) {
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

func (b *Transport) deleteMessage(seq uint64) error {
	s, err := b.js.Stream(b.ctx, b.stream)
	if err != nil {
		return err
	}
	return s.DeleteMsg(b.ctx, seq)
}

// claimHandover hands the oldest waiting task of a hand-over queue to a holder
// in this process, blocking until there is one. The task is the holder's for
// the queue's delivery TTL and is never offered again.
func (b *Transport) claimHandover(ctx context.Context, queue command.Queue, holder string) (command.Task, error) {
	for {
		wake := b.mirror.waiter()
		for _, c := range b.eligible(queue, time.Now(), 16) {
			if t, err := b.holdHandover(ctx, c, holder); err == nil {
				return t, nil
			} else if !errors.Is(err, errConflict) {
				return command.Task{}, err
			}
		}
		select {
		case <-ctx.Done():
			return command.Task{}, fmt.Errorf("cqrs-command-nats: claim on %q canceled: %w", queue, ctx.Err())
		case <-b.ctx.Done():
			return command.Task{}, errors.New("cqrs-command-nats: the bus is closed")
		case <-wake:
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (b *Transport) holdHandover(ctx context.Context, c mirrored, holder string) (command.Task, error) {
	decl, _ := command.Resolve(b.cfg.inventory, c.doc.Task.Queue, c.doc.Task.Kind)
	now := time.Now()
	t := c.doc.Task
	t.State, t.Attempt, t.NotBefore, t.UpdatedAt = command.StateRunning, t.Attempt+1, time.Time{}, now
	t.Lease = &command.Lease{Token: "ho." + nuid.Next(), Holder: holder, Until: now.Add(decl.Policy.DeliveryTTL)}
	doc := c.doc
	doc.Task = t
	if _, err := b.putDoc(ctx, c.key, doc, c.rev); err != nil {
		return command.Task{}, err
	}
	return t, nil
}

// Peek lists the tasks of a hand-over queue an adapter may be handed next,
// oldest first, changing nothing.
func (b *Transport) Peek(ctx context.Context, queue command.Queue, limit int) ([]command.Task, error) {
	if !b.handover(queue) {
		return nil, fmt.Errorf("%w: queue %q is not a hand-over queue", command.ErrInvalidRequest, queue)
	}
	if limit <= 0 {
		limit = 1 << 30
	}
	b.fresh(ctx)
	var out []command.Task
	for _, c := range b.eligible(queue, time.Now(), limit) {
		out = append(out, c.doc.Task)
	}
	return out, nil
}

// Acknowledge hands the message of a command id to a holder. It is idempotent
// while the hold lasts, so of several racing acknowledgements one takes the
// message and the others read back its lease. ErrNotFound when the queue has no
// such message, ErrNotOffered when it is not the next of its key.
func (b *Transport) Acknowledge(ctx context.Context, queue command.Queue, id command.CommandID, holder string) (command.Task, error) {
	if !b.handover(queue) {
		return command.Task{}, fmt.Errorf("%w: queue %q is not a hand-over queue", command.ErrInvalidRequest, queue)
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
				return command.Task{}, err
			}
			if doc != nil {
				found = &mirrored{doc: *doc, rev: rev, key: rk}
				break
			}
		}
		if found == nil {
			return command.Task{}, command.ErrNotFound
		}
		now := time.Now()
		t := b.viewOf(found.doc.Task, now)
		if t.State == command.StateRunning && t.Lease != nil {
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
				if now := b.viewOf(doc.Task, time.Now()); now.State == command.StateRunning && now.Lease != nil {
					return now, nil
				}
			}
			return command.Task{}, fmt.Errorf("%w: %q on %q is %s", command.ErrNotOffered, id, queue, t.State)
		}
		held, err := b.holdHandover(ctx, *found, holder)
		if errors.Is(err, errConflict) {
			continue // someone else changed it: read what they did
		}
		return held, err
	}
	return command.Task{}, fmt.Errorf("%w: %q on %q kept changing", command.ErrNotOffered, id, queue)
}

// Renew extends a held task's lease by one lease duration, for a handler that
// is still working. It tells the broker the message is in progress, so it is
// not delivered to another consumer, and moves the lease in the record. A lease
// that already lapsed, or was taken, is ErrLeaseLost.
func (b *Transport) Renew(ctx context.Context, taskUID, leaseToken string) error {
	rk, ok := keyOfUID(taskUID)
	if !ok {
		return command.ErrNotFound
	}
	for i := 0; i < maxWriteAttempts; i++ {
		err := b.renewOnce(ctx, rk, taskUID, leaseToken)
		if errors.Is(err, errConflict) {
			continue
		}
		return err
	}
	return command.ErrLeaseLost
}

// renewOnce is one read-modify-write attempt of Renew. A lost write race comes
// back as errConflict, for the caller to retry.
func (b *Transport) renewOnce(ctx context.Context, rk, taskUID, leaseToken string) error {
	doc, rev, err := b.getDoc(ctx, rk)
	if err != nil {
		return err
	}
	if doc == nil || doc.Task.UID != taskUID {
		return command.ErrNotFound
	}
	now := time.Now()
	t := b.viewOf(doc.Task, now)
	if t.State != command.StateRunning || t.Lease == nil || t.Lease.Token != leaseToken {
		return command.ErrLeaseLost
	}
	decl, _ := command.Resolve(b.cfg.inventory, t.Queue, t.Kind)
	lease := b.cfg.leaseDuration
	if decl.Policy.DeliveryTTL > 0 {
		lease = decl.Policy.DeliveryTTL
	}
	doc.Task.Lease = &command.Lease{Token: t.Lease.Token, Holder: t.Lease.Holder, Until: now.Add(lease)}
	if _, err := b.putDoc(ctx, rk, *doc, rev); err != nil {
		return err
	}
	if strings.HasPrefix(leaseToken, "$JS.ACK.") {
		_ = b.nc.Publish(leaseToken, []byte("+WPI"))
	}
	return nil
}
