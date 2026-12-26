// Package graph is the topology module's one query for the wiring graph with its
// windowed traffic, built from the one activity feed.
package graph

import (
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	conversations "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/topology/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/topology/domain"
)

// DefaultWindow is the traffic window when the caller names none.
const DefaultWindow = 5 * time.Minute

// Cluster reads the cached objects.
type Cluster interface {
	domain.Objects
	Synced(kind string) bool
}

// Activity reads the one activity feed.
type Activity interface {
	Edges(window time.Duration) []kernel.EdgeStat
	Since(cursor string, limit int) []kernel.ActivityEvent
	Health() kernel.StreamHealth
}

// Handler answers the graph query.
type Handler struct {
	cluster  Cluster
	activity Activity
	// counts is the conversations module's contract, nil when it is not composed.
	counts           conversations.Counts
	channel          func() string
	metricsAvailable func() bool
}

// New builds the handler. counts may be nil; channel names the served console
// Channel and metricsAvailable says whether a metrics backend is configured.
func New(cluster Cluster, activity Activity, counts conversations.Counts, channel func() string, metricsAvailable func() bool) *Handler {
	return &Handler{cluster: cluster, activity: activity, counts: counts, channel: channel, metricsAvailable: metricsAvailable}
}

// Handle builds the graph over window (DefaultWindow when zero).
func (h *Handler) Handle(window time.Duration) contract.Graph {
	if window <= 0 {
		window = DefaultWindow
	}
	out := contract.Graph{
		ConsoleChannel: h.channel(), Synced: h.synced(), Stream: h.activity.Health(),
		MetricsAvailable: h.metricsAvailable(), UnjoinedPipelines: []string{},
	}
	var badges map[string]contract.Badge
	if h.counts == nil {
		out.Unavailable = append(out.Unavailable, "conversations")
	} else {
		badges = badgesOf(h.counts.RouteActivity())
		out.UnjoinedPipelines = h.counts.UnjoinedPipelines(out.ConsoleChannel)
	}
	topo := domain.BuildTopology(h.cluster, badges)
	domain.ApplyTraffic(h.cluster, &topo, h.activity.Edges(window), window)
	out.Topology = topo
	if events := h.activity.Since("", 1); len(events) > 0 {
		out.OldestEvent = events[0].TS.Format(time.RFC3339Nano)
	}
	return out
}

func (h *Handler) synced() map[string]bool {
	out := map[string]bool{}
	for _, k := range append(append([]string{}, core.ConfigurableKinds...), core.InstallKinds...) {
		out[k] = h.cluster.Synced(k)
	}
	return out
}

func badgesOf(activity map[string]conversations.Activity) map[string]contract.Badge {
	out := make(map[string]contract.Badge, len(activity))
	for id, a := range activity {
		out[id] = contract.Badge{Active: a.Active, Recent: a.Recent}
	}
	return out
}
