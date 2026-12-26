package trigger

import (
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
)

// resultOf maps a reconcile command's answer to the controller-runtime
// result (design D9).
func resultOf(r contract.ReconcileResult) ctrl.Result {
	return ctrl.Result{RequeueAfter: r.RequeueAfter}
}
