package nats

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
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
	docs := b.mirror.all()
	now := time.Now()
	floor := b.runningFloor(docs, in, after, now)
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

// runningFloor is the line position a Running listing starts after: that of
// the task of the given command id, or zero when none is given or it is gone.
func (b *Transport) runningFloor(docs []*mirrored, in map[command.Queue]bool, after command.CommandID, now time.Time) uint64 {
	var floor uint64
	if after == "" {
		return floor
	}
	for _, d := range docs {
		// A consumed task is gone: its id is unknown, and the listing starts over.
		if in[d.doc.Task.Queue] && d.doc.Task.CommandID == after && b.viewOf(d.doc.Task, now).State != command.StateSucceeded {
			floor = max(floor, d.doc.Seq)
		}
	}
	return floor
}

// Stats counts one queue and kind.
func (b *Transport) Stats(ctx context.Context, queue command.Queue, kind command.Kind) (command.QueueStats, error) {
	b.fresh(ctx)
	if queue == "" {
		return command.QueueStats{}, fmt.Errorf("%w: Stats needs a queue", command.ErrInvalidRequest)
	}
	now := time.Now()
	acc := &statsAccumulator{now: now, out: command.QueueStats{Queue: queue, Kind: kind}}
	for _, d := range b.mirror.queueDocs(queue) {
		if !command.CountsTowardStats(queue, d.doc.Task.Kind, kind) {
			continue
		}
		acc.add(b.viewOf(d.doc.Task, now))
	}
	return acc.result(), nil
}

// statsAccumulator folds the views of one queue's tasks into its QueueStats.
type statsAccumulator struct {
	now                          time.Time
	out                          command.QueueStats
	oldestPending, oldestRunning time.Time
}

func (a *statsAccumulator) pending(t command.Task) {
	a.out.Pending++
	if a.oldestPending.IsZero() || t.SubmittedAt.Before(a.oldestPending) {
		a.oldestPending = t.SubmittedAt
		a.out.OldestPendingID, a.out.OldestPendingKey = t.CommandID, t.Key
	}
}

func (a *statsAccumulator) running(t command.Task) {
	a.out.Running++
	if a.oldestRunning.IsZero() || t.UpdatedAt.Before(a.oldestRunning) {
		a.oldestRunning = t.UpdatedAt
		a.out.OldestRunningID, a.out.OldestRunningKey = t.CommandID, t.Key
	}
}

func (a *statsAccumulator) add(t command.Task) {
	switch t.State {
	case command.StateQueued:
		a.pending(t)
	case command.StateRetrying:
		if t.NotBefore.After(a.now) {
			a.out.Scheduled++
		} else {
			a.pending(t)
		}
	case command.StateRunning:
		a.running(t)
	case command.StateDead:
		a.out.Dead++
		if t.Parked(a.now) {
			a.out.Parked++
		}
	case command.StateSucceeded, command.StateExpired:
	}
}

func (a *statsAccumulator) result() command.QueueStats {
	out := a.out
	if !a.oldestPending.IsZero() {
		out.OldestPendingAge = a.now.Sub(a.oldestPending)
	}
	if !a.oldestRunning.IsZero() {
		out.OldestRunningAge = a.now.Sub(a.oldestRunning)
	}
	return out
}

// Feed streams every change of a task, in order and without a gap. Zero starts
// at the next change; a sequence resumes after it. Every write of a record is
// one entry of the bucket's own stream, which is what this reads. It reads the
// shared bucket: the input family's records live in a bucket of their own,
// whose sequence is not this one's, so its changes are not on this feed, and
// its state is read through Stats and the listings.
func (b *Transport) Feed(ctx context.Context, resume command.Sequence) (<-chan command.TaskEvent, error) {
	s, err := b.js.Stream(ctx, b.shared.stream)
	if err != nil {
		return nil, fmt.Errorf("cqrs-command-nats: feed: %w", err)
	}
	start, err := feedStart(ctx, s, resume)
	if err != nil {
		return nil, err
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
	go forwardTaskEvents(ctx, msgs, out)
	return out, nil
}

// feedStart is the stream sequence a Feed begins at: the one after resume, or
// the next change when resume is zero.
func feedStart(ctx context.Context, s jetstream.Stream, resume command.Sequence) (uint64, error) {
	if resume != 0 {
		return uint64(resume) + 1, nil
	}
	info, err := s.Info(ctx)
	if err != nil {
		return 0, fmt.Errorf("cqrs-command-nats: feed: %w", err)
	}
	return info.State.LastSeq + 1, nil
}

// forwardTaskEvents reads the ordered consumer's messages and sends one
// TaskEvent per task record write on out until ctx or the consumer ends.
func forwardTaskEvents(ctx context.Context, msgs jetstream.MessagesContext, out chan<- command.TaskEvent) {
	defer close(out)
	go func() { <-ctx.Done(); msgs.Stop() }()
	for {
		m, err := msgs.Next()
		if err != nil {
			return
		}
		ev, ok := taskEventOf(m)
		if !ok {
			continue
		}
		select {
		case out <- ev:
		case <-ctx.Done():
			return
		}
	}
}

// taskEventOf maps one record write to its event. It reports false for a
// delete marker or a value this process never wrote.
func taskEventOf(m jetstream.Msg) (command.TaskEvent, bool) {
	md, err := m.Metadata()
	if err != nil {
		return command.TaskEvent{}, false
	}
	var d taskDoc
	if json.Unmarshal(m.Data(), &d) != nil || d.Task.UID == "" {
		return command.TaskEvent{}, false
	}
	t := d.Task
	return command.TaskEvent{
		Sequence: command.Sequence(md.Sequence.Stream), UID: t.UID, Queue: t.Queue, Kind: t.Kind, Key: t.Key,
		CommandID: t.CommandID, InvocationID: t.InvocationID, State: t.State, Attempt: t.Attempt, Code: t.Code,
	}, true
}
