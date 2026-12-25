package controller

import (
	"context"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/reconcilers"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// startFeed is the reconciler's event source (state-store design D-6): the
// store's Watch feed turned into reconcile requests, the way the informer on
// the Conversation CRD used to be. It runs under the controller's own start, so
// like every reconciler it works only while this process leads.
func (r *ConversationReconciler) startFeed(ctx context.Context, q workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
	go r.pumpFeed(ctx, q)
	return nil
}

func (r *ConversationReconciler) pumpFeed(ctx context.Context, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	reconcilers.Feed[state.Event[state.ConversationRecord]]{
		What:     "conversation",
		Open:     r.Conversations.Watch,
		Describe: describeEvent[state.ConversationRecord],
		List: func(ctx context.Context) ([]state.Key, error) {
			all, err := r.Conversations.List(ctx, state.ByAll, "")
			keys := make([]state.Key, 0, len(all))
			for i := range all {
				keys = append(keys, state.Key(all[i].Name))
			}
			return keys, err
		},
		Request: r.request,
	}.Pump(ctx, q)
}

func (r *ConversationReconciler) request(key state.Key) reconcile.Request {
	return reconcile.Request{NamespacedName: namespacedName(r.Namespaces.Conversations, string(key))}
}

// describeEvent is the domain-neutral reading of a store event the pump needs:
// its key, its resume revision and whether it is only a bookmark.
func describeEvent[T any](ev state.Event[T]) (state.Key, state.Revision, bool) {
	return ev.Key, ev.Resume, ev.Type == state.EventBookmark
}

func namespacedName(namespace, name string) types.NamespacedName {
	return types.NamespacedName{Namespace: namespace, Name: name}
}
