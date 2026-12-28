// Package config is the config module's composition: the configuration browser,
// its inventories, cross-checks and YAML. It also offers the cross-object
// findings to another module through its contract.
package config

import (
	"fmt"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/handler/browse"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/handler/findings"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/source"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/trigger"
)

// ID is the module's name: its registration, its route prefix and the key of
// console.modules.<id>.enabled.
const ID = "config"

const (
	version = "1.0.0"
	sdk     = "^1.0.0"
)

// Compose registers the module with the core and returns the contract another
// module reads the findings through.
func Compose(svc *core.Services) (contract.Findings, error) {
	cluster := source.NewCluster(svc.Cache)
	br := browse.New(cluster, source.NewManager(svc.Manager))
	fd := findings.New(cluster)

	prefix := "/api/" + ID + "/"
	err := svc.Registry.Register(core.Entry{
		ID: ID, Version: version, SDK: sdk,
		Permissions: []string{core.PermissionRead},
		Routes: []core.Route{
			read(http.MethodGet+" "+prefix+"kinds", trigger.Kinds(br)),
			read(http.MethodGet+" "+prefix+"findings", trigger.FindingsList(fd)),
			read(http.MethodGet+" "+prefix+"{kind}", trigger.Inventory(br)),
			read(http.MethodGet+" "+prefix+"{kind}/{name}", trigger.Detail(br)),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("compose %s: %w", ID, err)
	}
	svc.Stream.Add(trigger.Feed(br, cluster.Deltas))
	return fd, nil
}

func read(pattern string, h http.Handler) core.Route {
	return core.Route{Pattern: pattern, Handler: h, Permission: core.PermissionRead}
}
