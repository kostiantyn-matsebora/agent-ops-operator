// Package source is the topology module's readers of upstream systems: the
// cluster cache and the one activity connection.
package source

import (
	"time"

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

// Synced reports whether a kind has completed its first list.
func (c *Cluster) Synced(kind string) bool { return c.cache.Synced(kind) }

// Activity reads the one activity window.
type Activity struct{ window *core.ActivityWindow }

// NewActivity wraps the core's activity window.
func NewActivity(window *core.ActivityWindow) *Activity { return &Activity{window: window} }

// Edges aggregates per-edge rates and latencies over a window ending now.
func (a *Activity) Edges(window time.Duration) []kernel.EdgeStat { return a.window.Edges(window) }

// Since returns up to limit events after cursor.
func (a *Activity) Since(cursor string, limit int) []kernel.ActivityEvent {
	return a.window.Since(cursor, limit)
}

// Cursor is where the window stands.
func (a *Activity) Cursor() string { return a.window.Cursor() }

// Health describes the upstream link.
func (a *Activity) Health() kernel.StreamHealth { return a.window.StreamHealth() }
