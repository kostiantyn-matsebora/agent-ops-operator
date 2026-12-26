package trigger

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/reconcilers"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// conversationKind is the kind a controller reference names for a conversation.
const conversationKind = "Conversation"

// Conversation is the Conversation reconciler's trigger: the store's feed and
// the runtime pods' events turned into reconcile requests, each answered by one
// contract.ReconcileConversation command.
type Conversation struct {
	// Commands is the shared processor Reconcile sends its command on.
	Commands *command.Processor
	// Conversations is the store the feed watches.
	Conversations state.Collection[state.ConversationRecord]
	// Namespace is where a reconcile request for a conversation is addressed
	// (the conversations namespace).
	Namespace string
	// Concurrency is how many conversations reconcile at once.
	Concurrency int
	// MapPendingOnPodDelete answers which Pending conversations a freed runtime
	// slot wakes; the handler owns the admission rule, the trigger only routes.
	MapPendingOnPodDelete func(ctx context.Context, obj client.Object) []reconcile.Request
}

// Reconcile sends the reconcile command for one conversation.
func (t *Conversation) Reconcile(_ context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, err := command.Send[contract.ReconcileConversation, contract.ReconcileResult](t.Commands,
		contract.ReconcileConversation{Name: req.Name, Namespace: req.Namespace})
	return ctrl.Result{Requeue: res.Requeue, RequeueAfter: res.RequeueAfter}, err
}

// Start does nothing: a reconciler runs when the controller manager drives it
// (SetupWithManager), not on a loop of its own.
func (t *Conversation) Start(context.Context) error { return nil }

// SetupWithManager wires the controller. The conversations themselves arrive on
// the store's feed (design D-6) rather than from an informer on the CRD; a
// runtime pod is still a Kubernetes object under every backend, so its events
// stay on the manager's cache.
//
// Owns(&corev1.Pod{}) is spelled out as a Watches on the pod with the owner
// read off its controller reference: the builder's Owns needs For(<the
// Conversation type>), which is the dependency this change removes.
func (t *Conversation) SetupWithManager(mgr ctrl.Manager) error {
	reconcilers.Track("conversation", "Conversation")
	err := ctrl.NewControllerManagedBy(mgr).
		Named("conversation").
		WithOptions(controller.Options{MaxConcurrentReconciles: t.Concurrency}).
		WatchesRawSource(source.Func(t.startFeed)).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(t.mapPodToOwner)).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(t.MapPendingOnPodDelete),
			builder.WithPredicates(predicate.Funcs{
				CreateFunc:  func(event.CreateEvent) bool { return false },
				UpdateFunc:  func(event.UpdateEvent) bool { return false },
				GenericFunc: func(event.GenericEvent) bool { return false },
				DeleteFunc:  func(e event.DeleteEvent) bool { return isRuntimePod(e.Object) },
			})).
		Complete(t)
	if err != nil {
		return fmt.Errorf("set up the conversation controller: %w", err)
	}
	return nil
}

// isRuntimePod: the capacity watch only counts runtime pods.
func isRuntimePod(obj client.Object) bool {
	return obj.GetLabels()[kernel.LabelApp] == kernel.LabelAppValue
}

// mapPodToOwner routes a pod event to the conversation that controls the pod,
// exactly what Owns(&corev1.Pod{}) did.
func (t *Conversation) mapPodToOwner(_ context.Context, obj client.Object) []reconcile.Request {
	ref := metav1.GetControllerOf(obj)
	if ref == nil || ref.Kind != conversationKind {
		return nil
	}
	gv, err := schema.ParseGroupVersion(ref.APIVersion)
	if err != nil || gv.Group != agentopsv1alpha1.GroupVersion.Group {
		return nil
	}
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: obj.GetNamespace(), Name: ref.Name}}}
}

// startFeed is the reconciler's event source (state-store design D-6): the
// store's Watch feed turned into reconcile requests, the way the informer on the
// Conversation CRD used to be. It runs under the controller's own start, so
// like every reconciler it works only while this process leads.
func (t *Conversation) startFeed(ctx context.Context, q workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
	go t.pumpFeed(ctx, q)
	return nil
}

func (t *Conversation) pumpFeed(ctx context.Context, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	reconcilers.Feed[state.Event[state.ConversationRecord]]{
		What:     "conversation",
		Open:     t.Conversations.Watch,
		Describe: describeEvent[state.ConversationRecord],
		List: func(ctx context.Context) ([]state.Key, error) {
			all, err := t.Conversations.List(ctx, state.ByAll, "")
			keys := make([]state.Key, 0, len(all))
			for i := range all {
				keys = append(keys, state.Key(all[i].Name))
			}
			return keys, err
		},
		Request: t.request,
	}.Pump(ctx, q)
}

func (t *Conversation) request(key state.Key) reconcile.Request {
	return reconcile.Request{NamespacedName: types.NamespacedName{Namespace: t.Namespace, Name: string(key)}}
}

// describeEvent is the domain-neutral reading of a store event the pump needs:
// its key, its resume revision and whether it is only a bookmark.
func describeEvent[T any](ev state.Event[T]) (state.Key, state.Revision, bool) {
	return ev.Key, ev.Resume, ev.Type == state.EventBookmark
}
