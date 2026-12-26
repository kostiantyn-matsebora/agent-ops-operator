// Package source is the config module's readers of upstream systems: the
// cluster cache and the manager's capability resolution.
package source

import (
	"context"
	"fmt"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
)

// Cluster reads the cached objects of every configurable kind.
type Cluster struct{ cache *core.Cache }

// NewCluster wraps the core cache.
func NewCluster(cache *core.Cache) *Cluster { return &Cluster{cache: cache} }

// List returns the cached objects of a kind.
func (c *Cluster) List(kind string) []*kernel.Object { return c.cache.List(kind) }

// Get returns one cached object, nil when absent.
func (c *Cluster) Get(kind, name string) *kernel.Object { return c.cache.Get(kind, name) }

// Synced reports whether a kind has completed its first list.
func (c *Cluster) Synced(kind string) bool { return c.cache.Synced(kind) }

// Deltas subscribes to every change of the cache.
func (c *Cluster) Deltas() (<-chan core.Delta, func()) { return c.cache.Subscribe() }

// Manager reads what only the manager knows.
type Manager struct{ mgr *core.Manager }

// NewManager wraps the core's manager client.
func NewManager(mgr *core.Manager) *Manager { return &Manager{mgr: mgr} }

// Resolved reads a pipeline's authoritative capability resolution, which the
// console renders verbatim instead of recomputing.
func (m *Manager) Resolved(ctx context.Context, pipeline string) (*kernel.ResolvedCapabilities, error) {
	res, err := m.mgr.Resolved(ctx, pipeline)
	if err != nil {
		return nil, fmt.Errorf("resolve pipeline %s: %w", pipeline, err)
	}
	return res, nil
}
