package source

import (
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
)

// Cluster reads the cached objects: the Conversations, which the manager's state
// surface serves, and the wiring and pods a conversation is read against.
type Cluster struct{ cache *core.Cache }

// NewCluster wraps the core cache.
func NewCluster(cache *core.Cache) *Cluster { return &Cluster{cache: cache} }

// List returns the cached objects of a kind.
func (c *Cluster) List(kind string) []*kernel.Object { return c.cache.List(kind) }

// Get returns one cached object, nil when absent.
func (c *Cluster) Get(kind, name string) *kernel.Object { return c.cache.Get(kind, name) }

// Subscribe streams every change of the cache.
func (c *Cluster) Subscribe() (<-chan core.Delta, func()) { return c.cache.Subscribe() }

// Activity reads the one upstream activity window.
type Activity struct{ window *core.ActivityWindow }

// NewActivity wraps the core activity window.
func NewActivity(w *core.ActivityWindow) *Activity { return &Activity{window: w} }

// ForConversation returns the windowed events of one conversation.
func (a *Activity) ForConversation(name string) []kernel.ActivityEvent {
	return a.window.ForConversation(name)
}
