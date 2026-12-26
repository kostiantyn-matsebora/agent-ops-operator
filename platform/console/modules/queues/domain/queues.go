// Package domain holds the queues module's rules over plain data: which rows
// are waiting, and when a waiting row is called stuck rather than busy.
package domain

import (
	"sort"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/queues/contract"
)

// Thresholds past which a row is called stuck rather than busy. Deliberately
// generous: a false "stuck" badge on a healthy backlog would teach an operator
// to ignore the badge.
const (
	queuedStuckAfter   = 2 * time.Minute
	claimedStuckAfter  = 2 * time.Minute
	inflightStuckAfter = 15 * time.Minute
)

// phaseClosed is the phase of a conversation that ended.
const phaseClosed = "Closed"

// phasePending is the phase of a conversation waiting for a runtime slot.
const phasePending = "Pending"

// Delivery builds the delivery rows from the manager's queue picture. health
// reports an adapter's own Ready condition, so "nothing is claiming" is
// attributable to a pod that is down.
func Delivery(stats []kernel.QueueStat, health func(adapter string) kernel.Health) []contract.DeliveryRow {
	out := []contract.DeliveryRow{} //nolint:prealloc // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	for _, q := range stats {
		row := contract.DeliveryRow{
			Adapter: q.Adapter, Queued: q.Queued, Claimed: q.Claimed,
			OldestQueuedOpID: q.OldestQueuedOpID, OldestQueuedAgeSeconds: q.OldestQueuedAgeSeconds,
			OldestQueuedConv:  q.OldestQueuedConv,
			OldestClaimedOpID: q.OldestClaimedOpID, OldestClaimedAgeSeconds: q.OldestClaimedAgeSeconds,
			OldestClaimedConv: q.OldestClaimedConv,
			AdapterHealth:     health(q.Adapter),
			Stuck:             deliveryStuck(q),
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Adapter < out[j].Adapter })
	return out
}

// deliveryStuck reports claimed-and-wedged first: it means an adapter took the
// work and stopped, which is worse than one that never took it.
func deliveryStuck(q kernel.QueueStat) string {
	switch {
	case q.Claimed > 0 && q.OldestClaimedAgeSeconds > claimedStuckAfter.Seconds():
		return contract.StuckAdapterWedged
	case q.Queued > 0 && q.OldestQueuedAgeSeconds > queuedStuckAfter.Seconds():
		return contract.StuckNothingClaiming
	}
	return ""
}

// Work builds the work rows: conversations waiting on capacity or on their own
// serial lane. atCeiling says the runtime slots are full.
func Work(conversations, pipelines []*kernel.Object, atCeiling bool, now time.Time) []contract.WorkRow {
	out := []contract.WorkRow{}
	for _, obj := range conversations {
		if row, ok := workRow(obj, pipelines, atCeiling, now); ok {
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AgeSeconds > out[j].AgeSeconds })
	return out
}

func workRow(obj *kernel.Object, pipelines []*kernel.Object, atCeiling bool, now time.Time) (contract.WorkRow, bool) {
	v := kernel.ConversationView(obj)
	// A closed conversation is INERT (no place in the FIFO waiting set): it can
	// carry unpruned spec.inputs forever and nothing ever dispatches it again.
	if v.Status.Phase == phaseClosed {
		return contract.WorkRow{}, false
	}
	queued := len(v.Spec.Inputs)
	if queued == 0 && v.Status.Inflight == nil {
		return contract.WorkRow{}, false // nothing waiting and nothing out: not in any queue
	}
	row := contract.WorkRow{
		Conversation: obj.Metadata.Name, Title: v.Spec.Title,
		Pipeline: kernel.AttributePipeline(obj, pipelines), Phase: v.Status.Phase, Queued: queued,
		AgeSeconds: AgeSeconds(now, firstNonEmpty(v.Status.LastActivity, obj.Metadata.CreationTimestamp)),
	}
	switch {
	case v.Status.Inflight != nil:
		row.Inflight = v.Status.Inflight.RunID
		row.InflightAgeSeconds = AgeSeconds(now, v.Status.Inflight.DispatchedAt)
		if row.InflightAgeSeconds > inflightStuckAfter.Seconds() {
			// inflight far beyond typical run time: the RUNTIME is hung, and this
			// conversation is not queued at all
			row.Stuck = contract.StuckRuntimeHung
		}
	case atCeiling && v.Status.Phase == phasePending:
		// Capacity-bound is not broken. Naming it apart is what stops an
		// operator restarting a healthy system that is merely full.
		row.Stuck = contract.StuckAtCeiling
	}
	return row, true
}

// AtCeiling reports whether every runtime slot is in use.
func AtCeiling(inUse, limit int) bool { return limit > 0 && inUse >= limit }

// AgeSeconds is the time since an RFC 3339 stamp, zero when it is empty, unparsable
// or in the future.
func AgeSeconds(now time.Time, stamp string) float64 {
	if stamp == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		if t, err = time.Parse(time.RFC3339Nano, stamp); err != nil {
			return 0
		}
	}
	return max(now.Sub(t).Seconds(), 0)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
