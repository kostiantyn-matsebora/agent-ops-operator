package entrylog

import (
	"fmt"
	"sort"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

// NextWake is how long a blocked claim on queue may sleep: the earliest instant
// a retrying task's backoff elapses or a running task's lease lapses, or def
// when none is ahead.
func (l *Log) NextWake(queue command.Queue, now time.Time, def time.Duration) time.Duration {
	l.mu.RLock()
	defer l.mu.RUnlock()
	wait := def
	for _, rec := range l.live[queue] {
		t := l.fold(rec, now)
		switch {
		case t.State == command.StateRetrying:
			wait = sooner(wait, t.NotBefore, now)
		case t.State == command.StateRunning && t.Lease != nil:
			wait = sooner(wait, t.Lease.Until, now)
		}
	}
	return max(wait, time.Millisecond)
}

func sooner(wait time.Duration, at, now time.Time) time.Duration {
	if d := at.Sub(now); d > 0 && d < wait {
		return d
	}
	return wait
}

// Running lists the tasks of queues that run under a lease still in force, in
// log order: the set a consumer that lost its connection may still hold. When
// after names a command id, only tasks appended after the latest message of
// that id (on any of queues) are listed; an id the log does not know lists
// everything, so a resume from an unknown cursor starts at the oldest
// unacknowledged entry. A lapsed lease is not listed.
func (l *Log) Running(queues []command.Queue, after command.CommandID, now time.Time) []command.Task {
	l.mu.RLock()
	defer l.mu.RUnlock()
	floor := l.floorAfter(queues, after)
	var recs []*record
	for _, q := range queues {
		for _, rec := range l.live[q] {
			if rec.seq > floor {
				recs = append(recs, rec)
			}
		}
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].seq < recs[j].seq })
	var out []command.Task
	for _, rec := range recs {
		if t := l.fold(rec, now); t.State == command.StateRunning && t.Lease != nil {
			out = append(out, t)
		}
	}
	return out
}

// floorAfter is the sequence of the latest message of command id after on any
// of queues, or zero when after is empty or unknown. The caller holds l.mu.
func (l *Log) floorAfter(queues []command.Queue, after command.CommandID) uint64 {
	var floor uint64
	if after == "" {
		return floor
	}
	for _, q := range queues {
		for _, rec := range l.byCmd[cmdRef{q, after}] {
			floor = max(floor, rec.seq)
		}
	}
	return floor
}

// DeadTasks lists the dead tasks of queue (every queue when empty), oldest
// death first.
func (l *Log) DeadTasks(queue command.Queue, now time.Time) []command.Task {
	l.mu.RLock()
	defer l.mu.RUnlock()
	type dead struct {
		t   command.Task
		seq uint64
	}
	var found []dead
	for _, rec := range l.records {
		if queue != "" && rec.msg.Queue != queue {
			continue
		}
		if t := l.fold(rec, now); t.State == command.StateDead {
			found = append(found, dead{t, rec.seq})
		}
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].t.DeadAt.Equal(found[j].t.DeadAt) {
			return found[i].seq < found[j].seq
		}
		return found[i].t.DeadAt.Before(found[j].t.DeadAt)
	})
	out := make([]command.Task, len(found))
	for i := range found {
		out[i] = found[i].t
	}
	return out
}

// Stats snapshots the counts for one (queue, kind) pair.
func (l *Log) Stats(queue command.Queue, kind command.Kind, now time.Time) (command.QueueStats, error) {
	if queue == "" {
		return command.QueueStats{}, fmt.Errorf("%w: Stats needs a queue", command.ErrInvalidRequest)
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	s := &tally{out: command.QueueStats{Queue: queue, Kind: kind}, now: now}
	for _, rec := range l.records {
		if rec.msg.Queue == queue && command.CountsTowardStats(queue, rec.msg.Kind, kind) {
			s.add(l.fold(rec, now))
		}
	}
	if !s.oldestPending.IsZero() {
		s.out.OldestPendingAge = now.Sub(s.oldestPending)
	}
	if !s.oldestRunning.IsZero() {
		s.out.OldestRunningAge = now.Sub(s.oldestRunning)
	}
	return s.out, nil
}

type tally struct {
	out                          command.QueueStats
	now                          time.Time
	oldestPending, oldestRunning time.Time
}

func (s *tally) add(t command.Task) {
	switch t.State {
	case command.StateQueued:
		s.pending(t)
	case command.StateRetrying:
		if t.NotBefore.After(s.now) {
			s.out.Scheduled++
		} else {
			s.pending(t)
		}
	case command.StateRunning:
		s.out.Running++
		if s.oldestRunning.IsZero() || t.UpdatedAt.Before(s.oldestRunning) {
			s.oldestRunning = t.UpdatedAt
			s.out.OldestRunningID, s.out.OldestRunningKey = t.CommandID, t.Key
		}
	case command.StateDead:
		s.out.Dead++
		if t.Parked(s.now) {
			s.out.Parked++
		}
	case command.StateSucceeded, command.StateExpired:
		// Settled states are not part of the queue's statistics.
	}
}

func (s *tally) pending(t command.Task) {
	s.out.Pending++
	if s.oldestPending.IsZero() || t.SubmittedAt.Before(s.oldestPending) {
		s.oldestPending = t.SubmittedAt
		s.out.OldestPendingID, s.out.OldestPendingKey = t.CommandID, t.Key
	}
}
