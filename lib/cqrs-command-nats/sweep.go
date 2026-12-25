package nats

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

// Run sweeps until ctx ends. The sweep is safe on any replica: every change it
// makes is conditional on the revision it read, so two sweeps never both act.
func (b *Transport) Run(ctx context.Context) {
	t := time.NewTicker(b.cfg.sweepInterval)
	defer t.Stop()
	for {
		b.Sweep(ctx)
		select {
		case <-ctx.Done():
			return
		case <-b.ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Sweep makes the facts a record only implies, and removes what is finished:
//   - a lease that lapsed with its attempts spent, and a task waiting past its
//     TTL, are written as dead and expired, and a hand-over task's message is
//     dropped from the stream;
//   - a succeeded task is dropped once its dedup window has passed;
//   - dead letters are kept to their age and count;
//   - a convoy queue that has sat empty past the idle time is removed.
func (b *Transport) Sweep(ctx context.Context) {
	now := time.Now()
	var dead []*mirrored
	for _, d := range b.mirror.all() {
		if b.sweepRecord(ctx, d, now) {
			dead = append(dead, d)
		}
	}
	if over := len(dead) - b.cfg.deadLetterMaxCount; over > 0 {
		sort.Slice(dead, func(i, j int) bool { return dead[i].doc.Task.DeadAt.Before(dead[j].doc.Task.DeadAt) })
		for _, d := range dead[:over] {
			b.drop(ctx, d)
		}
	}
	b.sweepConvoys(ctx, now)
}

// sweepRecord settles or drops one record as its state asks, and reports
// whether it is a dead letter that is kept, for the count limit.
func (b *Transport) sweepRecord(ctx context.Context, d *mirrored, now time.Time) (keptDead bool) {
	decl, _ := command.Resolve(b.cfg.inventory, d.doc.Task.Queue, d.doc.Task.Kind)
	t := b.viewOf(d.doc.Task, now)
	switch t.State {
	case command.StateSucceeded:
		if now.After(t.SucceededAt.Add(decl.Policy.DedupWindow)) {
			b.drop(ctx, d)
		}
	case command.StateDead:
		if d.doc.Task.State != command.StateDead {
			b.settleImplied(ctx, d, t)
		}
		if now.Sub(t.DeadAt) > b.cfg.deadLetterMaxAge {
			b.drop(ctx, d)
			return false
		}
		return true
	case command.StateExpired:
		b.settleImplied(ctx, d, t)
		b.drop(ctx, d)
	case command.StateQueued, command.StateRunning, command.StateRetrying:
	}
	return false
}

// settleImplied writes what the record only implied, so it is a fact.
func (b *Transport) settleImplied(ctx context.Context, d *mirrored, t command.Task) {
	doc := d.doc
	doc.Task = t
	if _, err := b.putDoc(ctx, d.key, doc, d.rev); err == nil && b.handover(t.Queue) {
		_ = b.deleteMessage(doc.Seq)
	}
}

func (b *Transport) drop(ctx context.Context, d *mirrored) {
	if err := b.bucketOfKey(d.key).kv.Delete(ctx, d.key, jetstream.LastRevision(d.rev)); err == nil {
		b.mirror.remove(d.key, d.rev+1)
		if b.handover(d.doc.Task.Queue) {
			_ = b.deleteMessage(d.doc.Seq)
		}
	}
}

// sweepConvoys removes the convoy queues that hold nothing and have delivered
// nothing for the idle time. The registry entry goes first, by revision, so an
// entry made again meanwhile survives, then the consumer; a message that
// arrives later makes the queue again.
func (b *Transport) sweepConvoys(ctx context.Context, now time.Time) {
	convoys, err := b.convoys.List(ctx)
	if err != nil {
		return
	}
	s, err := b.js.Stream(ctx, b.stream)
	if err != nil {
		return
	}
	for _, cv := range convoys {
		b.sweepConvoy(ctx, s, cv, now)
	}
}

// sweepConvoy removes one convoy queue if it has been idle for the idle time.
func (b *Transport) sweepConvoy(ctx context.Context, s jetstream.Stream, cv Convoy, now time.Time) {
	cons, err := s.Consumer(ctx, cv.Consumer)
	if err != nil {
		if errors.Is(err, jetstream.ErrConsumerNotFound) && now.Sub(cv.CreatedAt) > b.cfg.convoyIdle {
			_ = b.convoys.Remove(ctx, cv)
		}
		return
	}
	if !b.isIdle(ctx, cons, now) {
		return
	}
	if err = b.convoys.Remove(ctx, cv); err == nil {
		_ = s.DeleteConsumer(ctx, cv.Consumer)
	}
}

// isIdle reports whether a convoy queue's consumer holds nothing and has
// delivered nothing for the idle time.
func (b *Transport) isIdle(ctx context.Context, cons jetstream.Consumer, now time.Time) bool {
	info, err := cons.Info(ctx)
	if err != nil || info.NumPending > 0 || info.NumAckPending > 0 {
		return false
	}
	last := info.Created
	if info.Delivered.Last != nil && info.Delivered.Last.After(last) {
		last = *info.Delivered.Last
	}
	return now.Sub(last) >= b.cfg.convoyIdle
}
