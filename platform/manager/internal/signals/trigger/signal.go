// Package trigger holds the signals module's reconcilers and the in.signal
// queue's consumer. Each turns an event into a command carrying the object key
// and maps the answer to a requeue — no rule lives here, and it names no other
// module (manager-modulith design D9).
package trigger

import (
	"context"
	"fmt"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/reconcilers"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/contract"
)

// DefaultConsumerConcurrency is the number of workers over the Signal work
// queue when none is configured (chart key signalConsumerConcurrency).
const DefaultConsumerConcurrency = 4

// kickBuffer is how many other-Signal passes housekeeping may have queued
// before a kick is dropped — the victim's own requeue reaches it.
const kickBuffer = 64

// FeedEvent is what the consumer needs of a store event: its key, its resume
// point and whether it is only a bookmark.
type FeedEvent struct {
	Key      state.Key
	Resume   state.Revision
	Bookmark bool
}

// Feed is the Signals collection's change feed as the trigger reads it: a
// watch from a resume point, and a listing of every key for the initial
// reconcile. The composition builds it over the store, so the trigger names no
// record type.
type Feed struct {
	Open func(ctx context.Context, resume state.Revision) (<-chan FeedEvent, error)
	List func(ctx context.Context) ([]state.Key, error)
}

// Signal is the Signal consumer pool's trigger: SIGNAL_CONSUMER_CONCURRENCY
// workers over one work queue keyed by Signal, fed by the Signals collection's
// feed rather than an informer on the CRD, plus the channel housekeeping uses
// to enqueue another Signal's pass. It runs on the leader only.
type Signal struct {
	// Commands is the shared processor Reconcile sends its command on.
	Commands *command.Processor
	// Feed is the Signals collection's change feed.
	Feed Feed
	// Namespace is the control namespace the requests the feed enqueues name.
	Namespace string
	// Concurrency is the worker count. Zero is DefaultConsumerConcurrency.
	Concurrency int

	kick chan event.GenericEvent
}

// Reconcile sends the reconcile command for one Signal.
func (t *Signal) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, err := command.SendWithContext[contract.ReconcileSignal, contract.ReconcileResult](t.Commands, ctx,
		contract.ReconcileSignal{Name: req.Name, Namespace: req.Namespace})
	return resultOf(res), err
}

// Start does nothing: a reconciler runs when the controller manager drives it
// (SetupWithManager), not on a loop of its own.
func (t *Signal) Start(context.Context) error { return nil }

// Kick enqueues another Signal's pass on the work queue. A full queue drops it:
// the victim's own requeue reaches it.
func (t *Signal) Kick(name string) {
	if t.kick == nil {
		return
	}
	obj := &metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: t.Namespace}}
	select {
	case t.kick <- event.GenericEvent{Object: obj}:
	default:
	}
}

func (t *Signal) concurrency() int {
	if t.Concurrency > 0 {
		return t.Concurrency
	}
	return DefaultConsumerConcurrency
}

// SetupWithManager wires the consumer pool.
func (t *Signal) SetupWithManager(mgr ctrl.Manager) error {
	reconcilers.Track("signal", "Signal")
	t.kick = make(chan event.GenericEvent, kickBuffer)
	err := ctrl.NewControllerManagedBy(mgr).
		Named("signal").
		WatchesRawSource(source.Func(t.StartFeed)).
		WatchesRawSource(source.Channel(t.kick, &handler.EnqueueRequestForObject{})).
		WithOptions(controller.Options{MaxConcurrentReconciles: t.concurrency()}).
		Complete(t)
	if err != nil {
		return fmt.Errorf("set up the signal controller: %w", err)
	}
	return nil
}

// StartFeed is the reconciler's event source: the store's Watch feed turned
// into reconcile requests, the way the informer on the Signal CRD used to be.
// It runs under the controller's own start, so like every reconciler it works
// only while this process leads.
func (t *Signal) StartFeed(ctx context.Context, q workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
	go reconcilers.Feed[FeedEvent]{
		What: "signal",
		Open: t.Feed.Open,
		Describe: func(ev FeedEvent) (state.Key, state.Revision, bool) {
			return ev.Key, ev.Resume, ev.Bookmark
		},
		List: t.Feed.List,
		Request: func(key state.Key) reconcile.Request {
			return reconcile.Request{NamespacedName: types.NamespacedName{Namespace: t.Namespace, Name: string(key)}}
		},
	}.Pump(ctx, q)
	return nil
}

// resultOf maps a reconcile command's answer to the controller-runtime
// result (design D9).
func resultOf(r contract.ReconcileResult) ctrl.Result {
	return ctrl.Result{RequeueAfter: r.RequeueAfter}
}
