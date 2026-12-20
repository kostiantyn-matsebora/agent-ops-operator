// Package ctrlruntime bridges the command transport to a controller-runtime
// manager. Opening the transport from the standard environment and registering
// its readiness and sweep is the same glue in every operator that uses the
// transport, so it lives here — an application supplies only its own replica
// count and any test-narrowing options.
package ctrlruntime

import (
	"context"
	"fmt"
	"net/http"

	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	commandnats "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command-nats"
)

// OpenAndRegister opens the command transport from the standard environment
// (the library owns the backend choice, connection config, inventory and open
// mechanics) and registers its lifecycle into mgr. replicas is the
// application's replica count; opts narrow the NATS Open.
func OpenAndRegister(mgr ctrl.Manager, namespace string, replicas int, opts ...commandnats.Option) (command.Transport, error) {
	setup, err := commandnats.OpenFromEnv(namespace, replicas, opts...)
	if err != nil {
		return nil, err
	}
	if setup.Conn == nil {
		return setup.Transport, nil
	}
	if t, ok := setup.Transport.(*commandnats.Transport); ok && len(t.Retired) > 0 {
		ctrl.Log.WithName("command-transport").Info("deleted the streams of the earlier log-based bus", "streams", t.Retired)
	}
	if err := mgr.AddReadyzCheck("command-transport", func(req *http.Request) error { return setup.Conn.Reachable(req.Context()) }); err != nil {
		return nil, fmt.Errorf("registering the command transport's readiness check: %w", err)
	}
	if sweep := setup.Sweep(); sweep != nil {
		if err := mgr.Add(nonLeaderRunnable(func(ctx context.Context) error { sweep(ctx); return nil })); err != nil {
			return nil, fmt.Errorf("registering the command transport's sweep: %w", err)
		}
	}
	return setup.Transport, nil
}

// nonLeaderRunnable runs fn on every replica, never only the leader: each
// replica's transport mirror holds its own consumed-task list, and a sweep
// done twice is harmless.
type nonLeaderRunnable func(ctx context.Context) error

func (f nonLeaderRunnable) Start(ctx context.Context) error { return f(ctx) }
func (nonLeaderRunnable) NeedLeaderElection() bool          { return false }