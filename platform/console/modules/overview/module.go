// Package overview is the overview module's composition: the installation at a
// glance, what is wrong with it and, only when a metrics backend is configured,
// its history charts.
package overview

import (
	"fmt"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	configcontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/overview/handler/history"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/overview/handler/summary"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/overview/source"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/overview/trigger"
)

// ID is the module's name: its registration, its route prefix and the key of
// console.modules.<id>.enabled.
const ID = "overview"

const (
	version = "1.0.0"
	sdk     = "^1.0.0"
)

// Compose registers the module with the core. findings is the config module's
// contract and may be nil: the rollup then goes without the derived findings and
// says so.
func Compose(svc *core.Services, findings configcontract.Findings) error {
	cluster := source.NewCluster(svc.Cache)
	sum := summary.New(svc.Config.Namespace, cluster, source.NewManager(svc.Manager), source.NewStream(svc.Activity), findings)
	metrics := source.NewMetrics(svc.Settings.MetricsURL)
	hist := history.New(metrics, func() int { return svc.Activity.StreamHealth().Events })

	// Whether history charts exist at all, which the page reads to offer them.
	svc.Gate.AddSessionFact(func(*http.Request, string) map[string]any {
		return map[string]any{"metrics": metrics.Available()}
	})

	prefix := "/api/" + ID + "/"
	err := svc.Registry.Register(core.Entry{
		ID: ID, Version: version, SDK: sdk,
		Permissions: []string{core.PermissionRead},
		Routes: []core.Route{
			read(http.MethodGet+" "+prefix+"summary", trigger.Overview(sum)),
			read(http.MethodGet+" "+prefix+"charts", trigger.Charts(hist)),
			read(http.MethodGet+" "+prefix+"charts/{chart}", trigger.Chart(hist)),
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
