package controller

import (
	"sort"
	"sync"
)

// ReconcilerInfo names one reconciler registration: the controller's name
// and the kind it reconciles.
type ReconcilerInfo struct {
	Name string
	Kind string
}

// The registration registry. Every SetupWithManager records its controller
// here, and the action-table test compares the set with
// docs/contracts/actions.md — a registered reconciler missing from that page
// fails the build (action-processing spec). A map keyed by controller name
// deduplicates: a test suite sets the same reconciler up more than once.
var (
	registryMu sync.Mutex                    //nolint:gochecknoglobals // process-wide record of SetupWithManager calls, read by the action-table test; injecting it would touch every reconciler
	registry   = map[string]ReconcilerInfo{} //nolint:gochecknoglobals // guarded by registryMu, see above
)

// trackReconciler records one registration. Called from SetupWithManager,
// never from Reconcile.
func trackReconciler(name, kind string) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[name] = ReconcilerInfo{Name: name, Kind: kind}
}

// RegisteredReconcilers returns every reconciler registered through
// SetupWithManager in this process, sorted by controller name.
func RegisteredReconcilers() []ReconcilerInfo {
	registryMu.Lock()
	defer registryMu.Unlock()
	out := make([]ReconcilerInfo, 0, len(registry))
	for _, info := range registry {
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
