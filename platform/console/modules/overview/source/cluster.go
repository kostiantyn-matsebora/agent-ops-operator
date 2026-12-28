package source

import (
	"context"
	"fmt"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
)

// Cluster reads the objects the overview summarises, from the core's one cache.
type Cluster struct {
	cache *core.Cache
}

// NewCluster wraps the core cache.
func NewCluster(cache *core.Cache) *Cluster { return &Cluster{cache: cache} }

// List returns the cached objects of a kind.
func (c *Cluster) List(kind string) []*kernel.Object { return c.cache.List(kind) }

// Synced reports whether a kind has completed its first list.
func (c *Cluster) Synced(kind string) bool { return c.cache.Synced(kind) }

// Manager reads the manager's own state.
type Manager struct {
	mgr *core.Manager
}

// NewManager wraps the core's manager client.
func NewManager(mgr *core.Manager) *Manager { return &Manager{mgr: mgr} }

// Status reads GET /status.
func (m *Manager) Status(ctx context.Context) (*kernel.ManagerStatus, error) {
	st, err := m.mgr.Status(ctx)
	if err != nil {
		return nil, fmt.Errorf("manager status: %w", err)
	}
	return st, nil
}

// Stream reads the health of the one upstream activity connection.
type Stream struct {
	activity *core.ActivityWindow
}

// NewStream wraps the core's activity window.
func NewStream(activity *core.ActivityWindow) *Stream { return &Stream{activity: activity} }

// Health reports the upstream link's state.
func (s *Stream) Health() kernel.StreamHealth { return s.activity.StreamHealth() }
