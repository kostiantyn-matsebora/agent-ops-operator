// Package topology is the topology module's composition: the wiring graph in its
// three views (model, components, infrastructure), its traffic, scoping and
// replay, all drawn from the one activity feed.
package topology

import (
	"fmt"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	conversations "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/topology/handler/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/topology/handler/graph"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/topology/source"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/topology/trigger"
)

// ID is the module's name: its registration, its route prefix and the key of
// console.modules.<id>.enabled.
const ID = "topology"

const (
	version = "1.0.0"
	sdk     = "^1.0.0"
)

// Compose registers the module with the core. counts is the conversations
// module's contract and may be nil: the graph then carries no conversation
// badges and says so.
func Compose(svc *core.Services, counts conversations.Counts) error {
	cluster := source.NewCluster(svc.Cache)
	window := source.NewActivity(svc.Activity)
	metricsAvailable := func() bool { return svc.Settings.MetricsURL() != "" }
	g := graph.New(cluster, window, counts, svc.Settings.PrimaryChannel, metricsAvailable)

	prefix := "/api/" + ID + "/"
	err := svc.Registry.Register(core.Entry{
		ID: ID, Version: version, SDK: sdk,
		Permissions: []string{core.PermissionRead},
		Routes: []core.Route{
			read(http.MethodGet+" "+prefix+"graph", trigger.GraphRoute(g)),
			read(http.MethodGet+" "+prefix+"activity", trigger.ActivityRoute(activity.New(window))),
		},
	})
	if err != nil {
		return fmt.Errorf("compose %s: %w", ID, err)
	}
	return nil
}

func read(pattern string, h http.Handler) core.Route {
	return core.Route{Pattern: pattern, Handler: h, Permission: core.PermissionRead}
}
