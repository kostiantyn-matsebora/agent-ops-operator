// Package reconcilers keeps the process-wide record of every reconciler
// registered on the controller manager. The action-table test compares it
// with docs/contracts/actions.md, so a reconciler missing from that page
// fails the build (action-processing spec).
package reconcilers

import (
	"sort"
	"sync"
)

// Info names one reconciler registration: the controller's name and the
// kind it reconciles.
type Info struct {
	Name string
	Kind string
}

// A map keyed by controller name deduplicates: a test suite sets the same
// reconciler up more than once.
var (
	mu       sync.Mutex          //nolint:gochecknoglobals // process-wide record of SetupWithManager calls, read by the action-table test; injecting it would touch every reconciler
	registry = map[string]Info{} //nolint:gochecknoglobals // guarded by mu, see above
)

// Track records one registration. Called from SetupWithManager, never from
// Reconcile.
func Track(name, kind string) {
	mu.Lock()
	defer mu.Unlock()
	registry[name] = Info{Name: name, Kind: kind}
}

// Registered returns every reconciler registered in this process, sorted by
// controller name.
func Registered() []Info {
	mu.Lock()
	defer mu.Unlock()
	out := make([]Info, 0, len(registry))
	for _, info := range registry {
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
