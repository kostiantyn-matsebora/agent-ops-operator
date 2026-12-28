// Package browse is the config module's use cases for the configuration
// browser: the index of kinds, one kind's inventory and one object's detail.
//
// Read-only, and that is a design position rather than a missing feature.
// Pipelines are THE wiring, the wiring is GitOps-managed, and a console that
// edits them competes with helmfile.
package browse

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/domain"
)

// resolveTimeout bounds the manager's capability resolution read.
const resolveTimeout = 5 * time.Second

var (
	// ErrUnknownKind is returned for a kind the configuration surface does not
	// know.
	ErrUnknownKind = errors.New("unknown kind")
	// ErrNotFound is returned for an object the cache does not hold.
	ErrNotFound = errors.New("not found")
)

// Cluster reads the cached objects.
type Cluster interface {
	domain.Objects
	Synced(kind string) bool
}

// Resolver reads a pipeline's capability resolution from the manager.
type Resolver interface {
	Resolved(ctx context.Context, pipeline string) (*kernel.ResolvedCapabilities, error)
}

// Handler answers the browse queries.
type Handler struct {
	cluster  Cluster
	resolver Resolver
}

// New builds the handler.
func New(cluster Cluster, resolver Resolver) *Handler {
	return &Handler{cluster: cluster, resolver: resolver}
}

// Known reports whether the configuration surface recognises kind. It is
// ConfigurableKinds and not the bare Kinds the Kubernetes watch is scoped to,
// since conversations and signals are known here too, sourced from the
// manager's state read surface.
func Known(kind string) bool {
	for _, k := range core.ConfigurableKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// Kinds is the index of every configurable kind.
func (h *Handler) Kinds() []contract.KindInfo {
	out := make([]contract.KindInfo, 0, len(core.ConfigurableKinds))
	for _, k := range core.ConfigurableKinds {
		out = append(out, contract.KindInfo{Kind: k, Title: kernel.Singular[k], Count: len(h.cluster.List(k)), Synced: h.cluster.Synced(k)})
	}
	return out
}

// Inventory lists every object of a kind, each with the count of findings that
// name it.
func (h *Handler) Inventory(kind string) ([]contract.InventoryRow, error) {
	if !Known(kind) {
		return nil, fmt.Errorf("%w %s", ErrUnknownKind, kind)
	}
	byObject := map[string]int{}
	for _, f := range domain.Findings(h.cluster) {
		if f.Kind == kind {
			byObject[f.Name]++
		}
	}
	objs := h.cluster.List(kind)
	rows := make([]contract.InventoryRow, 0, len(objs))
	for _, o := range objs {
		rows = append(rows, domain.InventoryRow(o, byObject[o.Metadata.Name]))
	}
	return rows, nil
}

// Row is the row the inventory would serve for one object. The live feed sends
// it too, so a browser holding that listing writes it straight in: two
// implementations of this projection would be two answers to "what does this
// object look like in a list".
func (h *Handler) Row(kind string, o *kernel.Object) contract.InventoryRow {
	n := 0
	for _, f := range domain.Findings(h.cluster) {
		if f.Kind == kind && f.Name == o.Metadata.Name {
			n++
		}
	}
	return domain.InventoryRow(o, n)
}

// DetailOf projects one object into the detail a kind page shows, WITHOUT the
// manager's resolved capabilities. That composition is the manager's answer,
// fetched per request, so the live feed cannot carry it and a Pipeline detail is
// re-read instead of applied.
func (h *Handler) DetailOf(kind string, obj *kernel.Object) contract.Detail {
	health, _, _ := kernel.HealthOf(obj)
	out := contract.Detail{
		Object: obj, Health: health, Conditions: obj.Conditions(),
		YAML: domain.ObjectYAML(obj), UsedBy: domain.InboundRefs(h.cluster, kind, obj.Metadata.Name), Findings: []contract.Finding{},
	}
	for _, f := range domain.Findings(h.cluster) {
		if f.Kind == kind && f.Name == obj.Metadata.Name {
			out.Findings = append(out.Findings, f)
		}
	}
	return out
}

// Detail reads one object with its findings, who references it and, for a
// Pipeline, the manager's resolved capabilities.
func (h *Handler) Detail(ctx context.Context, kind, name string) (contract.Detail, error) {
	if !Known(kind) {
		return contract.Detail{}, fmt.Errorf("%w %s", ErrUnknownKind, kind)
	}
	obj := h.cluster.Get(kind, name)
	if obj == nil {
		return contract.Detail{}, fmt.Errorf("%w: %s %s", ErrNotFound, kernel.Singular[kind], name)
	}
	out := h.DetailOf(kind, obj)
	if kind == kernel.KindPipelines {
		h.resolve(ctx, name, &out)
	}
	return out, nil
}

func (h *Handler) resolve(ctx context.Context, pipeline string, out *contract.Detail) {
	ctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	res, err := h.resolver.Resolved(ctx, pipeline)
	if err != nil {
		out.ResolvedError = err.Error()
		return
	}
	out.Resolved = res
}
