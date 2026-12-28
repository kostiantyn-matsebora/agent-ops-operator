// Package channel is the console channel adapter component: the console's
// identity as a channel. It reads the manager's op stream for the console
// channel, hands each op to the conversations module through that module's
// contract and acknowledges it once. It is receipt-only: it calls no /done, and
// posts nothing through the channel contract.
//
// It never imports the signal adapter component, and the signal adapter never
// imports it.
package channel

import (
	"context"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/channel/handler/ops"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/channel/handler/serve"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/channel/source"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/channel/trigger"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	conversations "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

// Component is the composed channel adapter.
type Component struct {
	adapter   string
	stream    trigger.Stream
	ops       trigger.OpHandler
	refresher trigger.Refresher
}

// New composes the component over the core and the conversations module's
// contract. The manager client carries the channel identity (ADAPTER_TOKEN).
func New(cfg *core.Config, settings *core.Settings, receiver conversations.OpReceiver) *Component {
	mgr := source.NewManager(core.NewManager(cfg.ManagerURL, cfg.AdapterToken))
	return &Component{
		adapter:   cfg.AdapterName,
		stream:    mgr,
		ops:       ops.New(cfg.AdapterName, receiver, mgr),
		refresher: serve.New(cfg.AdapterName, mgr, settings),
	}
}

// Run serves the component until ctx ends.
func (c *Component) Run(ctx context.Context) {
	c.refresher.Refresh(ctx)
	go trigger.RefreshChannels(ctx, c.refresher)
	trigger.ServeOps(ctx, c.adapter, c.stream, c.ops)
}
