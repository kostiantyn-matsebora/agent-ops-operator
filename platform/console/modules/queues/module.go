// Package queues is the queues module's composition: the work and delivery
// queues, their stalled flags and the active cooldowns, answering "has an agent
// not replied because it is queued, or because it is stuck".
package queues

import (
	"fmt"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/queues/handler/snapshot"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/queues/source"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/queues/trigger"
)

// ID is the module's name: its registration, its route prefix and the key of
// console.modules.<id>.enabled.
const ID = "queues"

const (
	version = "1.0.0"
	sdk     = "^1.0.0"
)

// Compose registers the module with the core.
func Compose(svc *core.Services) error {
	snap := snapshot.New(source.NewCluster(svc.Cache), source.NewManager(svc.Manager))
	err := svc.Registry.Register(core.Entry{
		ID: ID, Version: version, SDK: sdk,
		Permissions: []string{core.PermissionRead},
		Routes: []core.Route{{
			Pattern: http.MethodGet + " /api/" + ID + "/summary", Handler: trigger.Summary(snap), Permission: core.PermissionRead,
		}},
	})
	if err != nil {
		return fmt.Errorf("compose %s: %w", ID, err)
	}
	svc.Stream.Add(trigger.Feed(snap, trigger.FeedInterval))
	return nil
}
