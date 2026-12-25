package controller

import "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/reconcilers"

// ReconcilerInfo names one reconciler registration: the controller's name
// and the kind it reconciles.
type ReconcilerInfo = reconcilers.Info

// trackReconciler records one registration. Called from SetupWithManager,
// never from Reconcile. The record itself is foundation/reconcilers', shared
// with the modules' own triggers.
func trackReconciler(name, kind string) { reconcilers.Track(name, kind) }

// RegisteredReconcilers returns every reconciler registered through
// SetupWithManager in this process, sorted by controller name.
func RegisteredReconcilers() []ReconcilerInfo { return reconcilers.Registered() }
