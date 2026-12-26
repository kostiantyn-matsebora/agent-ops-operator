// Package contract is what the config module offers another component: the
// cross-object findings it derives, as plain data. It is the only package of the
// module another component may import.
package contract

import "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"

// Finding is one cross-object problem the console derived itself, rather than a
// condition a reconciler wrote.
type Finding struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Check   string `json:"check"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
	// Ref names the object that failed to resolve, when there is one.
	Ref string `json:"ref,omitempty"`
}

// Findings is how another module reads them. The overview's problem rollup is
// its one consumer.
type Findings interface {
	Findings() []Finding
}

// InboundRef is one object that references this one — the "used by these 2
// pipelines" answer, which is what tells an operator whether deleting something
// is safe.
type InboundRef struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Field string `json:"field"`
	// Icon is the REFERENCING object's own declared icon, verbatim, so a
	// "used by" chip draws it with no second request (entity-icons, design
	// D-4's second bullet).
	Icon string `json:"icon,omitempty"`
}

// KindInfo is one entry of the configuration index.
type KindInfo struct {
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Count  int    `json:"count"`
	Synced bool   `json:"synced"`
}

// InventoryRow is one CR in a per-kind listing.
type InventoryRow struct {
	Name string `json:"name"`
	// Icon is the object's declared icon reference, verbatim, for every
	// authored kind, so a list draws it beside the name as every other
	// mention of the object does.
	Icon string `json:"icon,omitempty"`
	// UID/Created/Labels/Annotations come along because a list is where an
	// operator scans, and leaving them out sends them to kubectl for facts the
	// watch cache already holds.
	UID         string             `json:"uid,omitempty"`
	Created     string             `json:"created,omitempty"`
	Labels      map[string]string  `json:"labels,omitempty"`
	Annotations map[string]string  `json:"annotations,omitempty"`
	Health      kernel.Health      `json:"health"`
	Conditions  []kernel.Condition `json:"conditions,omitempty"`
	Summary     string             `json:"summary,omitempty"`
	// Columns are the kind-specific facts a list of THIS kind should show — a
	// Pipeline row is not a Channel row, and a generic table would make both
	// useless.
	Columns map[string]string `json:"columns,omitempty"`
	// Findings counts the console's own cross-object problems for this object,
	// so a list flags what a detail view explains.
	Findings int `json:"findings"`
}

// Detail is one CR with everything the detail view needs.
type Detail struct {
	Object     *kernel.Object     `json:"object"`
	Health     kernel.Health      `json:"health"`
	Conditions []kernel.Condition `json:"conditions,omitempty"`
	YAML       string             `json:"yaml"`
	UsedBy     []InboundRef       `json:"usedBy"`
	Findings   []Finding          `json:"findings"`
	// Resolved is present on Pipeline detail ONLY, fetched from the manager and
	// rendered verbatim. The console must not recompute capability composition —
	// see manager.go.
	Resolved      *kernel.ResolvedCapabilities `json:"resolved,omitempty"`
	ResolvedError string                       `json:"resolvedError,omitempty"`
}
