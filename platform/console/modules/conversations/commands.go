// Package conversations is the conversations module's composition. This file
// holds the command surface only; the rest of the module is moved in beside it.
package conversations

import (
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/handler/command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/source"
)

// NewCommander composes the command surface. The credential is the projected
// Channel key `commandToken`, read from this pod's environment on every call,
// and the manager sees it as a bearer token. The frontend never holds it.
func NewCommander(cfg *core.Config) contract.Commander {
	token := func() string { return core.ProjectedCredential(core.CredentialCommandToken) }
	mgr := core.NewManager(cfg.ManagerURL, "").WithTokenFunc(token)
	return command.New(source.NewCommand(mgr), token)
}
