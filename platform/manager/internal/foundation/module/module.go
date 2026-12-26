// Package module is the contract a module's composition entry speaks
// (manager-modulith design D8). cmd/manager and the module start harness
// (test/modtest) both compose a module through it, so the module cannot tell
// which of the two called it.
package module

import (
	"context"

	ctrl "sigs.k8s.io/controller-runtime"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
)

// Env is what a module's entry receives: the processors it registers its
// handlers on, and the bus its async commands post to. The module's own
// collections are NOT here — the caller closes over them, so a module is
// handed only its own state.
type Env struct {
	Commands *command.Processor
	Queries  *query.Processor
	Bus      command.Transport
}

// Trigger is what a module's entry returns to be run: a poller, a consumer,
// anything with a start that returns when its context is done.
type Trigger interface {
	Start(ctx context.Context) error
}

// Attacher is a trigger driven by the controller manager rather than by its
// own loop — a reconciler. The caller attaches it to the manager instead of
// running Start, so the manager's leader election gates it as before. The
// method is controller-runtime's own idiom, so a reconciler needs no adapter.
type Attacher interface {
	SetupWithManager(mgr ctrl.Manager) error
}

// Entry is a module's one composition function: it registers the module's
// handlers on Env and returns the triggers to run.
type Entry func(Env) ([]Trigger, error)
