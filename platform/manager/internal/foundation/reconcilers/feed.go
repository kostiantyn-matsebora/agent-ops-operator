package reconcilers

import (
	"context"
	"time"

	"github.com/go-logr/logr"

	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// feedRetryDelay is how long the feed waits before asking the store for a new
// watch after the last one ended.
const feedRetryDelay = time.Second

// feedResumeGrace is how short a watch may live, having delivered nothing,
// before its resume point is presumed unusable and the feed relists instead.
const feedResumeGrace = time.Second

// Feed turns one store's Watch into reconcile requests (state-store design
// D-6, D-14): the Conversation and the Signal reconcilers run the same loop
// over different event types, so the loop is written once. E is the store's
// event type.
type Feed[E any] struct {
	// What names the records, for the log lines.
	What string
	// Open starts a Watch from a resume point.
	Open func(ctx context.Context, resume state.Revision) (<-chan E, error)
	// Describe reads an event's key, its resume point, and whether it is a
	// bookmark (a resume point only, naming no record).
	Describe func(E) (key state.Key, resume state.Revision, bookmark bool)
	// List returns the key of every record the store holds.
	List func(ctx context.Context) ([]state.Key, error)
	// Request builds the reconcile request of a key.
	Request func(state.Key) reconcile.Request
}

// Pump keeps one Watch open for as long as ctx lives, resuming from the last
// revision it delivered. A watch with no resume point is followed by a relist of
// every record, started AFTER the watch so no change falls between the two —
// duplicates are harmless, a reconcile is idempotent. That relist is also the
// informer's own initial list.
func (f Feed[E]) Pump(ctx context.Context, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	logger := log.FromContext(ctx).WithName("state-feed")
	var resume state.Revision
	for ctx.Err() == nil {
		resume = f.pumpOnce(ctx, q, logger, resume)
		select {
		case <-ctx.Done():
			return
		case <-time.After(feedRetryDelay):
		}
	}
}

// pumpOnce opens the feed once, forwards it until it closes and returns the
// resume point the next open starts from — empty when the store refused the
// last one, so the next open relists.
func (f Feed[E]) pumpOnce(ctx context.Context, q workqueue.TypedRateLimitingInterface[reconcile.Request], logger logr.Logger, resume state.Revision) state.Revision {
	started := time.Now()
	events, err := f.Open(ctx, resume)
	if err != nil {
		logger.Error(err, "opening the "+f.What+" feed")
		// A resume point the store rejects would otherwise be retried once a
		// second forever; start over and relist instead.
		return ""
	}
	logger.Info("opened the feed", "what", f.What, "resume", string(resume))
	if resume == "" {
		f.enqueueAll(ctx, q)
	}
	last, delivered := f.forward(events, q)
	logger.Info("the feed ended", "what", f.What, "delivered", delivered, "resume", string(last))
	switch {
	case delivered:
		return last
	case resume != "" && time.Since(started) < feedResumeGrace:
		return "" // the resume point was refused: start over and relist
	}
	return resume
}

// forward enqueues the key of every event until the feed closes, and reports
// the last resume point it saw.
func (f Feed[E]) forward(events <-chan E, q workqueue.TypedRateLimitingInterface[reconcile.Request]) (last state.Revision, delivered bool) {
	for ev := range events {
		key, resume, bookmark := f.Describe(ev)
		if !bookmark {
			q.Add(f.Request(key))
		}
		last, delivered = resume, true
	}
	return last, delivered
}

// enqueueAll requests a reconcile of every record the store holds. The list is
// the only thing that reconciles a record already present when the watch
// opens, and a failed one is never repeated by the watch, so it is retried at
// the feed's retry delay until it succeeds or ctx ends.
func (f Feed[E]) enqueueAll(ctx context.Context, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	for {
		keys, err := f.List(ctx)
		if err == nil {
			for _, key := range keys {
				q.Add(f.Request(key))
			}
			log.FromContext(ctx).WithName("state-feed").Info("enqueued every record", "what", f.What, "count", len(keys))
			return
		}
		log.FromContext(ctx).Error(err, "listing "+f.What+"s for the initial reconcile; retrying")
		select {
		case <-ctx.Done():
			return
		case <-time.After(feedRetryDelay):
		}
	}
}
