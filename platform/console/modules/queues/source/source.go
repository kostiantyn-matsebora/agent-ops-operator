// Package source is the queues module's readers of upstream systems: the
// cluster cache and the manager's own state, the one place the delivery queue
// exists.
package source

import (
	"context"
	"fmt"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
)

// Cluster reads the cached objects.
type Cluster struct{ cache *core.Cache }

// NewCluster wraps the core cache.
func NewCluster(cache *core.Cache) *Cluster { return &Cluster{cache: cache} }

// List returns the cached objects of a kind.
func (c *Cluster) List(kind string) []*kernel.Object { return c.cache.List(kind) }

// Get returns one cached object, nil when absent.
func (c *Cluster) Get(kind, name string) *kernel.Object { return c.cache.Get(kind, name) }

// Manager reads the manager's /status.
type Manager struct{ mgr *core.Manager }

// NewManager wraps the core's manager client.
func NewManager(mgr *core.Manager) *Manager { return &Manager{mgr: mgr} }

// Status reads GET /status.
func (m *Manager) Status(ctx context.Context) (*kernel.ManagerStatus, error) {
	st, err := m.mgr.Status(ctx)
	if err != nil {
		return nil, fmt.Errorf("manager /status unreachable: %w", err)
	}
	return st, nil
}
