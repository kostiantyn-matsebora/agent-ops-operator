package memory

import (
	"context"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/entrylog"
)

// store is the shared engine one or more handle values read and write
// through. Methods named ...Locked assume the caller holds mu.
type store struct {
	mu sync.Mutex

	baseClock func() time.Time
	// offsetNanos is how far Backing.Advance has moved the clock past the
	// base clock — atomic so now() never needs mu.
	offsetNanos   atomic.Int64
	inventory     []command.Declaration
	leaseDuration time.Duration

	log *entrylog.Log
	seq uint64 // the last sequence given to an entry

	entries []entrylog.Entry    // every entry, as appended, for Backing.Entries
	events  []command.TaskEvent // one per entry, the gap-free history Feed replays
	wake    chan struct{}       // closed and replaced on every append
}

func (s *store) now() time.Time {
	return s.baseClock().Add(time.Duration(s.offsetNanos.Load()))
}

func (s *store) advance(d time.Duration) {
	s.offsetNanos.Add(int64(d))
	s.mu.Lock()
	s.notifyLocked()
	s.mu.Unlock()
}

func (s *store) leaseDur() time.Duration { return s.leaseDuration }

func (s *store) notifyLocked() {
	close(s.wake)
	s.wake = make(chan struct{})
}

// appendLocked gives the entry the next sequence and applies it. Under mu the
// condition a planned append carries (the subject still ends where the plan
// saw it) always holds, so it is not re-checked: there is no second writer.
func (s *store) appendLocked(ap entrylog.Append) {
	s.seq++
	s.log.Apply(s.seq, ap.Entry)
	s.entries = append(s.entries, ap.Entry)
	s.events = append(s.events, ap.Entry.Event(s.seq))
	if ap.Entry.Type == entrylog.TypeSucceeded {
		s.removeConsumedLocked(ap.Entry.UID)
	}
	s.notifyLocked()
}

// removeConsumedLocked drops every entry of a task that succeeded: a consumed
// message leaves the log, like a regular queue's. It is the only removal the
// store ever makes, and it only ever removes the entries of a settled task. The
// Feed's history is a separate record of transitions and is not touched.
func (s *store) removeConsumedLocked(uid string) {
	s.log.TakeConsumed(s.now(), 0)
	kept := s.entries[:0]
	for i := range s.entries {
		if s.entries[i].UID != uid {
			kept = append(kept, s.entries[i])
		}
	}
	s.entries = kept
}

func (s *store) submit(req command.SubmitRequest) (command.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, err := s.log.PlanSubmit(req, s.now())
	if err != nil {
		return command.Task{}, err
	}
	if sub.Existing != nil {
		return *sub.Existing, nil
	}
	s.appendLocked(sub.Append)
	return sub.Task, nil
}

func (s *store) claim(ctx context.Context, queue command.Queue, consumerID string) (command.Task, error) {
	return s.claimWith(ctx, queue, func(now time.Time) []entrylog.Claim {
		return s.log.PlanClaim(queue, consumerID, now, s.leaseDuration)
	})
}

// claimKey is claim over the one key's tasks alone.
func (s *store) claimKey(ctx context.Context, queue command.Queue, key command.Key, consumerID string) (command.Task, error) {
	return s.claimWith(ctx, queue, func(now time.Time) []entrylog.Claim {
		return s.log.PlanClaimKey(queue, key, consumerID, now, s.leaseDuration)
	})
}

// claimWith blocks until plan offers a claim, appends it and returns its task,
// or until ctx is done.
func (s *store) claimWith(ctx context.Context, queue command.Queue, plan func(time.Time) []entrylog.Claim) (command.Task, error) {
	for {
		s.mu.Lock()
		now := s.now()
		if plans := plan(now); len(plans) > 0 {
			s.appendLocked(plans[0].Append)
			s.mu.Unlock()
			return plans[0].Task, nil
		}
		wait := s.log.NextWake(queue, now, defaultPollInterval)
		waitCh := s.wake
		s.mu.Unlock()

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return command.Task{}, fmt.Errorf("command: claim on %q canceled: %w", queue, ctx.Err())
		case <-waitCh:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (s *store) settle(taskUID, leaseToken string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ap, err := s.log.PlanSettle(taskUID, leaseToken, s.now())
	if err != nil {
		return err
	}
	s.appendLocked(ap)
	return nil
}

func (s *store) fail(taskUID, leaseToken string, code command.ErrorCode, detail string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.log.PlanFail(taskUID, leaseToken, code, detail, s.now())
	if err != nil {
		return err
	}
	s.appendLocked(f.Append)
	return nil
}

func (s *store) getTask(uid string) (command.Task, error) {
	t, ok := s.log.Task(uid, s.now())
	if !ok {
		return command.Task{}, command.ErrNotFound
	}
	return t, nil
}

func (s *store) deadLetters(queue command.Queue) ([]command.Task, error) {
	return s.log.DeadTasks(queue, s.now()), nil
}

func (s *store) running(queues []command.Queue, after command.CommandID) []command.Task {
	return s.log.Running(queues, after, s.now())
}

func (s *store) stats(queue command.Queue, kind command.Kind) (command.QueueStats, error) {
	return s.log.Stats(queue, kind, s.now())
}

func (s *store) feed(ctx context.Context, resume command.Sequence) <-chan command.TaskEvent {
	s.mu.Lock()
	next := len(s.events)
	if resume != 0 {
		next = int(min(resume, math.MaxInt))
	}
	s.mu.Unlock()

	out := make(chan command.TaskEvent)
	go func() {
		defer close(out)
		for {
			pending, waitCh := s.pendingFrom(next)
			if !deliverEvents(ctx, out, pending) {
				return
			}
			next += len(pending)
			select {
			case <-ctx.Done():
				return
			case <-waitCh:
			}
		}
	}()
	return out
}

// pendingFrom copies the events from index next on, with the channel that
// closes when another is appended.
func (s *store) pendingFrom(next int) ([]command.TaskEvent, chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	from := min(next, len(s.events))
	return append([]command.TaskEvent(nil), s.events[from:]...), s.wake
}

// deliverEvents sends events in order, reporting false when ctx ended first.
func deliverEvents(ctx context.Context, out chan<- command.TaskEvent, events []command.TaskEvent) bool {
	for i := range events {
		select {
		case out <- events[i]:
		case <-ctx.Done():
			return false
		}
	}
	return true
}

// entriesSnapshot copies every entry appended so far, in order.
func (s *store) entriesSnapshot() []entrylog.Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]entrylog.Entry(nil), s.entries...)
}

func (s *store) peek(queue command.Queue, limit int) []command.Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.log.Offered(queue, limit, s.now())
}

func (s *store) waitingKey(queue command.Queue, key command.Key, limit int) []command.Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.log.UnsettledKey(queue, key, limit, s.now())
}

func (s *store) acknowledge(queue command.Queue, id command.CommandID, holder string) (command.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, existing, err := s.log.PlanAcknowledge(queue, id, holder, s.now())
	if err != nil {
		return command.Task{}, err
	}
	if existing != nil {
		return *existing, nil
	}
	s.appendLocked(c.Append)
	return c.Task, nil
}

// purge removes every unsettled task of key on queue and their entries. No
// entry is appended and no event is published: a purge is not a transition of
// any task, and in particular not a success.
func (s *store) purge(queue command.Queue, key command.Key) {
	s.mu.Lock()
	defer s.mu.Unlock()
	gone := map[string]bool{}
	for _, uid := range s.log.Purge(queue, key) {
		gone[uid] = true
	}
	kept := s.entries[:0]
	for i := range s.entries {
		if !gone[s.entries[i].UID] {
			kept = append(kept, s.entries[i])
		}
	}
	s.entries = kept
	s.notifyLocked()
}
