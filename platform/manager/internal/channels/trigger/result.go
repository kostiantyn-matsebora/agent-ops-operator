package trigger

import (
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
)

// resultOf maps a reconcile command's answer to the controller-runtime result.
func resultOf(r contract.ReconcileResult) ctrl.Result {
	return ctrl.Result{RequeueAfter: r.RequeueAfter}
}
