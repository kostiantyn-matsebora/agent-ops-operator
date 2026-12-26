package nats

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/nats-io/nuid"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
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
		t, retry, err := b.submitOnce(ctx, req, decl, rk)
		if retry {
			continue // another submitter won; read what it wrote
		}
		return t, err
	}
	return command.Task{}, fmt.Errorf("cqrs-command-nats: submit %q: the record kept changing", req.CommandID)
}

// submitOnce is one read-publish-write attempt of Submit. retry is true when a
// concurrent submitter's write won the record.
func (b *Transport) submitOnce(ctx context.Context, req command.SubmitRequest, decl command.Declaration, rk string) (t command.Task, retry bool, err error) {
	now := time.Now()
	cur, rev, err := b.getDoc(ctx, rk)
	if err != nil {
		return command.Task{}, false, err
	}
	if cur != nil {
		old := b.viewOf(cur.Task, now)
		if old.Suppresses(now, decl.Policy.DedupWindow) {
			return old, false, nil
		}
		if archiveErr := b.archiveSettled(ctx, cur, old); archiveErr != nil {
			return command.Task{}, false, archiveErr
		}
	}
	uid := newUID(rk)
	m := message.NewMessage(uid, req.Payload)
	m.SetContext(ctx)
	m.Metadata.Set(KeyMetadata, string(req.Key))
	m.Metadata.Set(metaUID, uid)
	seq, err := b.pub.PublishSeq(string(req.Queue), m) //nolint:contextcheck // the context travels on the message itself
	if err != nil {
		return command.Task{}, false, err
	}
	doc := taskDoc{Seq: seq, Task: command.Task{
		UID: uid, CommandID: req.CommandID, Queue: req.Queue, Kind: req.Kind, Key: req.Key,
		Payload: req.Payload, InvocationID: req.InvocationID, State: command.StateQueued,
		MaxAttempts: decl.Policy.Attempts, SubmittedAt: now, UpdatedAt: now,
	}}
	if _, err = b.putDoc(ctx, rk, doc, rev); err != nil {
		if errors.Is(err, errConflict) {
			return command.Task{}, true, nil
		}
		return command.Task{}, false, err
	}
	return doc.Task, false, nil
}

// archiveSettled keeps a dead or expired task that a new submit replaces, so
// it still reads back by its uid. Any other state is left alone.
func (b *Transport) archiveSettled(ctx context.Context, cur *taskDoc, old command.Task) error {
	if old.State != command.StateDead && old.State != command.StateExpired {
		return nil
	}
	arch := *cur
	arch.Task = old
	if _, err := b.putDoc(ctx, archiveKey(old.UID), arch, 0); err != nil && !errors.Is(err, errConflict) {
		return err
	}
	return nil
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
	sub.ackWait = b.leaseOf(decl)
	sub.maxDeliver = maxDeliverOf(decl)
	sub.renew = false
	ch, err := sub.Subscribe(b.ctx, string(queue))
	if err != nil {
		return nil, err
	}
	b.subs = append(b.subs, sub)
	b.feeds[queue] = ch
	return ch, nil
}

// leaseOf is how long a claim under decl runs before the broker hands the
// message on: a hand-over queue's delivery TTL, else the queue's own ack wait,
// else the bus-wide lease.
func (b *Transport) leaseOf(decl command.Declaration) time.Duration {
	switch {
	case decl.Policy.DeliveryTTL > 0:
		return decl.Policy.DeliveryTTL
	case decl.Policy.AckWait > 0:
		return decl.Policy.AckWait
	}
	return b.cfg.leaseDuration
}

// maxDeliverOf is how many times the broker delivers a message of decl: its
// attempts, or without limit for a NeverDrop queue, whose message must stay
// deliverable however often it failed.
func maxDeliverOf(decl command.Declaration) int {
	if decl.Policy.NeverDrop {
		return -1
	}
	return max(decl.Policy.Attempts, 1)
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
	rec, ok := b.awaitRecord(ctx, m, rk)
	if !ok {
		return command.Task{}, false, nil
	}
	doc, rev := &rec.doc, rec.rev
	if doc.Task.UID != uid {
		m.Ack() // superseded or orphaned
		return command.Task{}, false, nil
	}
	now := time.Now()
	t, ok := b.takeable(ctx, m, rec, now)
	if !ok {
		return command.Task{}, false, nil
	}
	token := m.Metadata.Get(metaReply)
	t.State, t.NotBefore, t.UpdatedAt = command.StateRunning, time.Time{}, now
	t.Attempt = attemptOf(m, doc.Task.Attempt)
	decl, _ := command.Resolve(b.cfg.inventory, t.Queue, t.Kind)
	t.Lease = &command.Lease{Token: token, Holder: holder, Until: now.Add(b.leaseOf(decl))}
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

// awaitRecord reads the record of a delivered message. ok is false when the
// message was answered to the broker instead: the record could not be read, or
// never landed.
func (b *Transport) awaitRecord(ctx context.Context, m *message.Message, rk string) (*mirrored, bool) {
	doc, rev, err := b.getDoc(ctx, rk)
	if err != nil {
		b.nack(m, 500*time.Millisecond)
		return nil, false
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
			return nil, false
		case <-time.After(takeRecordRetryDelay):
		}
		if doc, rev, err = b.getDoc(ctx, rk); err != nil {
			b.nack(m, 500*time.Millisecond)
			return nil, false
		}
	}
	if doc == nil { // the record genuinely never landed: let the broker redeliver
		b.nack(m, 200*time.Millisecond)
		return nil, false
	}
	return &mirrored{doc: *doc, rev: rev, key: rk}, true
}

// takeable answers the broker for a message whose task is not claimable now
// and reports false, or returns the task's current view and true.
func (b *Transport) takeable(ctx context.Context, m *message.Message, rec *mirrored, now time.Time) (command.Task, bool) {
	t := b.viewOf(rec.doc.Task, now)
	switch {
	case t.State == command.StateDead && rec.doc.Task.State != command.StateDead:
		settled := rec.doc
		settled.Task = t // a lease that lapsed with its attempts spent: make it a fact
		_, _ = b.putDoc(ctx, rec.key, settled, rec.rev)
		m.Ack()
	case t.State.Settled():
		m.Ack()
	case t.State == command.StateRetrying && t.NotBefore.After(now):
		b.nack(m, t.NotBefore.Sub(now))
	case t.State == command.StateRunning:
		b.nack(m, time.Second) // held elsewhere, and its lease still holds
	default:
		return t, true
	}
	return command.Task{}, false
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
		if entrylog.Retries(decl.Policy, code, t.Attempt, t.MaxAttempts) {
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
	for i := 0; i < maxWriteAttempts; i++ {
		err := b.answerOnce(ctx, uid, token, next)
		if errors.Is(err, errConflict) {
			continue
		}
		return err
	}
	return command.ErrLeaseLost
}

// answerOnce is one read-modify-write attempt of answer. A lost write race
// comes back as errConflict, for the caller to retry.
func (b *Transport) answerOnce(ctx context.Context, uid, token string, next func(command.Task, command.Declaration, time.Time) (command.Task, reply)) error {
	rk, ok := keyOfUID(uid)
	if !ok {
		return command.ErrNotFound
	}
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
	if _, err = b.putDoc(ctx, rk, *doc, rev); err != nil {
		return err
	}
	b.release(token, rep, *doc)
	return nil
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
		return fmt.Errorf("cqrs-command-nats: delete message %d: %w", seq, err)
	}
	if err = s.DeleteMsg(b.ctx, seq); err != nil {
		return fmt.Errorf("cqrs-command-nats: delete message %d: %w", seq, err)
	}
	return nil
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

func (b *Transport) holdHandover(ctx context.Context, c *mirrored, holder string) (command.Task, error) {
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
	cands := b.eligible(queue, time.Now(), limit)
	if len(cands) == 0 {
		return nil, nil
	}
	out := make([]command.Task, 0, len(cands))
	for _, c := range cands {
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
		t, retry, err := b.acknowledgeOnce(ctx, queue, id, holder)
		if retry {
			continue // someone else changed it: read what they did
		}
		return t, err
	}
	return command.Task{}, fmt.Errorf("%w: %q on %q kept changing", command.ErrNotOffered, id, queue)
}

// acknowledgeOnce is one attempt of Acknowledge. retry is true when another
// acknowledgement changed the record under this one.
func (b *Transport) acknowledgeOnce(ctx context.Context, queue command.Queue, id command.CommandID, holder string) (t command.Task, retry bool, err error) {
	found, err := b.findHandover(ctx, queue, id)
	if err != nil {
		return command.Task{}, false, err
	}
	now := time.Now()
	view := b.viewOf(found.doc.Task, now)
	if view.State == command.StateRunning && view.Lease != nil {
		return view, false, nil
	}
	b.fresh(ctx)
	offered, ok := b.offeredTask(queue, now, found.key)
	if !ok {
		// Another acknowledgement may have taken it since: read the record
		// itself, and answer with the lease that won.
		if won, held := b.heldTask(ctx, found.key); held {
			return won, false, nil
		}
		return command.Task{}, false, fmt.Errorf("%w: %q on %q is %s", command.ErrNotOffered, id, queue, view.State)
	}
	found.doc.Task = offered
	held, err := b.holdHandover(ctx, found, holder)
	if errors.Is(err, errConflict) {
		return command.Task{}, true, nil
	}
	return held, false, err
}

// findHandover reads the record of a command id on a hand-over queue, or
// ErrNotFound when no kind of the queue holds one.
func (b *Transport) findHandover(ctx context.Context, queue command.Queue, id command.CommandID) (*mirrored, error) {
	for _, d := range b.cfg.inventory {
		if d.Queue != familyOf(queue) || d.Policy.DeliveryTTL <= 0 {
			continue
		}
		rk := taskKey(queue, d.Kind, id)
		doc, rev, err := b.getDoc(ctx, rk)
		if err != nil {
			return nil, err
		}
		if doc != nil {
			return &mirrored{doc: *doc, rev: rev, key: rk}, nil
		}
	}
	return nil, command.ErrNotFound
}

// offeredTask is the task of a record key if it is among the queue's next
// eligible ones.
func (b *Transport) offeredTask(queue command.Queue, now time.Time, key string) (command.Task, bool) {
	for _, c := range b.eligible(queue, now, 1<<30) {
		if c.key == key {
			return c.doc.Task, true
		}
	}
	return command.Task{}, false
}

// heldTask reads a record and reports it when a lease holds it.
func (b *Transport) heldTask(ctx context.Context, key string) (command.Task, bool) {
	doc, _, err := b.getDoc(ctx, key)
	if err != nil || doc == nil {
		return command.Task{}, false
	}
	t := b.viewOf(doc.Task, time.Now())
	return t, t.State == command.StateRunning && t.Lease != nil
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
	lease := b.leaseOf(decl)
	doc.Task.Lease = &command.Lease{Token: t.Lease.Token, Holder: t.Lease.Holder, Until: now.Add(lease)}
	if _, err := b.putDoc(ctx, rk, *doc, rev); err != nil {
		return err
	}
	if strings.HasPrefix(leaseToken, "$JS.ACK.") {
		_ = b.nc.Publish(leaseToken, []byte("+WPI"))
	}
	return nil
}
