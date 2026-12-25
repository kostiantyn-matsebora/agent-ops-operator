package trigger

import (
	"context"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
)

// requeueAllIn maps an event on a referenced kind back to every holder in the
// object's namespace. Referenced kinds are few and holders fewer, so requeue
// them all rather than index who names what.
func requeueAllIn(c client.Reader, newList func() client.ObjectList) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []ctrl.Request {
		list := newList()
		if err := c.List(ctx, list, client.InNamespace(obj.GetNamespace())); err != nil {
			return nil
		}
		items, err := apimeta.ExtractList(list)
		if err != nil {
			return nil
		}
		var reqs []ctrl.Request
		for _, item := range items {
			if o, ok := item.(client.Object); ok {
				reqs = append(reqs, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(o)})
			}
		}
		return reqs
	}
}

// resultOf maps a reconcile command's answer to the controller-runtime
// result (design D9).
func resultOf(r contract.ReconcileResult) ctrl.Result {
	return ctrl.Result{RequeueAfter: r.RequeueAfter}
}
