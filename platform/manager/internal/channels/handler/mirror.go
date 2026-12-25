package handler

import (
	"context"
	"sort"

	"sigs.k8s.io/controller-runtime/pkg/log"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

// noteChannel records which adapter serves a channel's queue and, when the
// channel is new, wakes Run so an in-process provider gets its consumer.
func (q *OpQueue) noteChannel(channel, adapter string) {
	if channel == "" || adapter == "" {
		return
	}
	q.mu.Lock()
	q.init()
	_, known := q.channelAdapter[channel]
	q.channelAdapter[channel] = adapter
	wake := q.poolWake
	q.mu.Unlock()
	if !known {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

func (q *OpQueue) knowsChannel(channel string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.init()
	_, ok := q.channelAdapter[channel]
	return ok
}

// channelsOf lists the channels serving adapter, sorted, from what this
// process has learned plus ChannelsFor's answer.
func (q *OpQueue) channelsOf(adapter string) []string {
	q.mu.Lock()
	q.init()
	set := map[string]bool{}
	for ch, a := range q.channelAdapter {
		if a == adapter {
			set[ch] = true
		}
	}
	q.mu.Unlock()
	if q.ChannelsFor != nil {
		for _, ch := range q.ChannelsFor(context.Background(), adapter) {
			set[ch] = true
		}
	}
	out := make([]string, 0, len(set))
	for ch := range set {
		out = append(out, ch)
	}
	sort.Strings(out)
	return out
}

// markFromState applies one task's current state to the local pending/
// settled mirror (design D-10) — the one choke point every Submit, Claim,
// Settle/Fail and Feed-fed transition in this file goes through.
// markFromState applies one task's current state to the local pending/
// settled mirror (design D-10). pending tracks EVERY non-final state
// (Queued, Running, Retrying) — cleared on Succeeded, Dead or Expired
// alike. settled is narrower, Succeeded ONLY: a Dead task must never look
// settled here, or a failed stable op's own recovery (reconciliation re-
// deriving it) would be hidden behind this local cache exactly as
// Complete's own 2026-08-13 incident describes — see enqueue's own doc
// comment for the one place settled feeds back into a decision.
func (q *OpQueue) markFromState(id string, taskState command.TaskState) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.init()
	switch taskState {
	case command.StateSucceeded:
		delete(q.pending, id)
		q.markSettledLocked(id)
	case command.StateDead, command.StateExpired:
		delete(q.pending, id)
	default: // StateQueued, StateRunning, StateRetrying
		q.pending[id] = true
	}
}

// markSettledLocked records id as settled, with the SAME bounded ring
// eviction the old in-memory queue's own "recent" map used. Called with mu
// held.
func (q *OpQueue) markSettledLocked(id string) {
	if q.settled[id] {
		return
	}
	q.settled[id] = true
	q.settledRing = append(q.settledRing, id)
	if len(q.settledRing) > settledWindowSize {
		delete(q.settled, q.settledRing[0])
		q.settledRing = q.settledRing[1:]
	}
}

// adopt records a Running task's claim in this process, as claimFrom does for
// one it claimed itself. task.Lease must be non-nil (Transport.Running guarantees it).
func (q *OpQueue) adopt(ctx context.Context, task command.Task, adapter string) (*Op, bool) {
	op, err := decodeOp(string(task.CommandID), task.Payload)
	if err != nil {
		log.FromContext(ctx).Error(err, "decode running channel op", "task", task.UID)
		return nil, false
	}
	op.channelType = adapter
	op.enqueuedAt = task.SubmittedAt
	op.claimedAt = task.UpdatedAt
	q.mu.Lock()
	q.init()
	q.claimed[op.ID] = newClaimEntry(task, op)
	q.mu.Unlock()
	q.markFromState(op.ID, task.State)
	cp := *op
	return &cp, true
}

// adoptRunning finds the Running task of command id on any channel queue this
// process knows and adopts its claim, so an acknowledgement that reaches a
// replica other than the one that made the claim still settles it rather than
// leaving the op to lapse and be delivered again. False when nothing runs
// under that id (a duplicate acknowledgement, a lapsed lease).
func (q *OpQueue) adoptRunning(ctx context.Context, id string) (claimEntry, bool) {
	q.mu.Lock()
	q.init()
	channels := make(map[string]string, len(q.channelAdapter))
	for ch, adapter := range q.channelAdapter {
		channels[ch] = adapter
	}
	q.mu.Unlock()
	for channel, adapter := range channels {
		tasks, err := q.Transport.Running(ctx, []command.Queue{command.OutQueue(channel)}, "")
		if err != nil {
			continue
		}
		for i := range tasks {
			task := &tasks[i]
			if string(task.CommandID) != id {
				continue
			}
			if _, ok := q.adopt(ctx, *task, adapter); !ok {
				return claimEntry{}, false
			}
			q.mu.Lock()
			entry, ok := q.claimed[id]
			q.mu.Unlock()
			return entry, ok
		}
	}
	return claimEntry{}, false
}

// channelOpsConsumerID names every acknowledgement this surface makes, for a
// human reading a Lease's Holder back (/state/tasks) — never consulted by Settle
// or Fail.
const channelOpsConsumerID = "channel-ops"

// newClaimEntry is the claim record of one task handed to an adapter, whichever
// replica made the hand-over.
func newClaimEntry(task command.Task, op *Op) claimEntry {
	return claimEntry{uid: task.UID, token: leaseTokenOf(task), attempt: task.Attempt, maxAttempts: task.MaxAttempts, op: op}
}

func leaseTokenOf(t command.Task) string {
	if t.Lease == nil {
		return ""
	}
	return t.Lease.Token
}
