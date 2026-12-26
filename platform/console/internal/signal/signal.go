// Package signal is the console signal adapter component: the console's
// identity as an originator. It posts a person's typed message to the manager
// as an ordinary chat signal and offers the conversations module one door to
// do it through, its contract.
//
// It never imports the channel adapter component and the channel adapter never
// imports it, so an op the channel side renders can never come back as a signal
// from this side (ADA-5).
package signal

import (
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/signal/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/signal/handler/submit"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/signal/source"
)

// New composes the component. With no signal token or no source name the
// Submitter reports itself unavailable instead of being nil.
func New(cfg *core.Config) contract.Submitter {
	if !cfg.CanOriginate() {
		return submit.New(nil, nil)
	}
	mgr := core.NewManager(cfg.ManagerURL, cfg.SignalAdapterToken)
	return submit.New(source.NewInbound(mgr, cfg.SignalSourceName), nil)
}
