package nats

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

// GetTask reads one task by uid, from its record. A task that succeeded has
// been consumed: ErrNotFound, though its command id stays suppressed for the
// queue's dedup window.
func (b *Transport) GetTask(ctx context.Context, taskUID string) (command.Task, error) {
	rk, ok := keyOfUID(taskUID)
	if !ok {
		return command.Task{}, command.ErrNotFound
	}
	doc, _, err := b.getDoc(ctx, rk)
	if err != nil {
		return command.Task{}, err
	}
	if doc == nil || doc.Task.UID != taskUID {
		if doc, _, err = b.getDoc(ctx, archiveKey(taskUID)); err != nil {
			return command.Task{}, err
		}
		if doc == nil {
			return command.Task{}, command.ErrNotFound
		}
	}
	t := b.viewOf(doc.Task, time.Now())
	if t.State == command.StateSucceeded {
		return command.Task{}, command.ErrNotFound
	}
	return t, nil
}

// DeadLetters lists the dead tasks of a queue, or of every queue when none is
// named, oldest first.
func (b *Transport) DeadLetters(ctx context.Context, queue command.Queue) ([]command.Task, error) {
	b.fresh(ctx)
	now := time.Now()
	var out []command.Task
	for _, d := range b.mirror.all() {
		if queue != "" && d.doc.Task.Queue != queue {
			continue
		}
		if t := b.viewOf(d.doc.Task, now); t.State == command.StateDead {
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].DeadAt.Before(out[j].DeadAt) })
	return out, nil
}

// Running lists the tasks held under a live lease on the queues, in line order,
// those after the command id when one is given.
func (b *Transport) Running(ctx context.Context, queues []command.Queue, after command.CommandID) ([]command.Task, error) {
	b.fresh(ctx)
	in := map[command.Queue]bool{}
	for _, q := range queues {
		in[q] = true
	}
	var floor uint64
	docs := b.mirror.all()
	now := time.Now()
	if after != "" {
		for _, d := range docs {
			// A consumed task is gone: its id is unknown, and the listing starts over.
			if in[d.doc.Task.Queue] && d.doc.Task.CommandID == after && b.viewOf(d.doc.Task, now).State != command.StateSucceeded {
				floor = max(floor, d.doc.Seq)
			}
		}
	}
	var out []command.Task
	for _, d := range docs {
		if !in[d.doc.Task.Queue] || d.doc.Seq <= floor {
			continue
		}
		if t := b.viewOf(d.doc.Task, now); t.State == command.StateRunning && t.Lease != nil {
			out = append(out, t)
		}
	}
	return out, nil
}

// Stats counts one queue and kind.
func (b *Transport) Stats(ctx context.Context, queue command.Queue, kind command.Kind) (command.QueueStats, error) {
	b.fresh(ctx)
	if queue == "" {
		return command.QueueStats{}, fmt.Errorf("%w: Stats needs a queue", command.ErrInvalidRequest)
	}
	now := time.Now()
	out := command.QueueStats{Queue: queue, Kind: kind}
	var oldestPending, oldestRunning time.Time
	pending := func(t command.Task) {
		out.Pending++
		if oldestPending.IsZero() || t.SubmittedAt.Before(oldestPending) {
			oldestPending = t.SubmittedAt
			out.OldestPendingID, out.OldestPendingKey = t.CommandID, t.Key
		}
	}
	for _, d := range b.mirror.queueDocs(queue) {
		if !command.CountsTowardStats(queue, d.doc.Task.Kind, kind) {
			continue
		}
		switch t := b.viewOf(d.doc.Task, now); t.State {
		case command.StateQueued:
			pending(t)
		case command.StateRetrying:
			if t.NotBefore.After(now) {
				out.Scheduled++
			} else {
				pending(t)
			}
		case command.StateRunning:
			out.Running++
			if oldestRunning.IsZero() || t.UpdatedAt.Before(oldestRunning) {
				oldestRunning = t.UpdatedAt
				out.OldestRunningID, out.OldestRunningKey = t.CommandID, t.Key
			}
		case command.StateDead:
			out.Dead++
			if t.Parked(now) {
				out.Parked++
			}
		}
	}
	if !oldestPending.IsZero() {
		out.OldestPendingAge = now.Sub(oldestPending)
	}
	if !oldestRunning.IsZero() {
		out.OldestRunningAge = now.Sub(oldestRunning)
	}
	return out, nil
}

// Feed streams every change of a task, in order and without a gap. Zero starts
// at the next change; a sequence resumes after it. Every write of a record is
// one entry of the bucket's own stream, which is what this reads.
func (b *Transport) Feed(ctx context.Context, resume command.Sequence) (<-chan command.TaskEvent, error) {
	s, err := b.js.Stream(ctx, b.tasksStream)
	if err != nil {
		return nil, fmt.Errorf("cqrs-command-nats: feed: %w", err)
	}
	start := uint64(resume) + 1
	if resume == 0 {
		info, err := s.Info(ctx)
		if err != nil {
			return nil, fmt.Errorf("cqrs-command-nats: feed: %w", err)
		}
		start = info.State.LastSeq + 1
	}
	cons, err := s.OrderedConsumer(ctx, jetstream.OrderedConsumerConfig{
		DeliverPolicy: jetstream.DeliverByStartSequencePolicy, OptStartSeq: start,
	})
	if err != nil {
		return nil, fmt.Errorf("cqrs-command-nats: feed: open ordered consumer: %w", err)
	}
	msgs, err := cons.Messages()
	if err != nil {
		return nil, fmt.Errorf("cqrs-command-nats: feed: %w", err)
	}
	out := make(chan command.TaskEvent)
	go func() {
		defer close(out)
		go func() { <-ctx.Done(); msgs.Stop() }()
		for {
			m, err := msgs.Next()
			if err != nil {
				return
			}
			md, err := m.Metadata()
			if err != nil {
				continue
			}
			var d taskDoc
			if json.Unmarshal(m.Data(), &d) != nil || d.Task.UID == "" {
				continue // a delete marker, or a value this process never wrote
			}
			t := d.Task
			ev := command.TaskEvent{
				Sequence: command.Sequence(md.Sequence.Stream), UID: t.UID, Queue: t.Queue, Kind: t.Kind, Key: t.Key,
				CommandID: t.CommandID, InvocationID: t.InvocationID, State: t.State, Attempt: t.Attempt, Code: t.Code,
			}
			select {
			case out <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}
