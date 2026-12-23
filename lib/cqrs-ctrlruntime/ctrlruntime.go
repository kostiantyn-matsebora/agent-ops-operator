// Package ctrlruntime bridges the command transport to a controller-runtime
// manager. Opening the transport from the standard environment and registering
// its readiness and sweep is the same glue in every operator that uses the
// transport, so it lives here — an application supplies only its own replica
// count and any test-narrowing options, through fluent configuration.
package ctrlruntime

import (
	"context"
	"fmt"
	"net/http"

	ctrl "sigs.k8s.io/controller-runtime"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	commandnats "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command-nats"
)

// Open begins fluent configuration opening the command transport from the
// standard environment and registering its lifecycle into mgr. Usage:
//
//	ctrlruntime.Open(mgr).Scope(ns).Replicas(n).Apply()
//
// The backend choice, connection config, inventory and open mechanics are the
// library's; Apply reads them from the environment.
func Open(mgr ctrl.Manager) *OpenBuilder { return &OpenBuilder{mgr: mgr} }

// OpenBuilder is the fluent open configuration.
type OpenBuilder struct {
	mgr      ctrl.Manager
	scope    string
	replicas int
	opts     []commandnats.Option
}

// Scope sets the namespace the buckets are scoped to.
func (b *OpenBuilder) Scope(s string) *OpenBuilder { b.scope = s; return b }

// Replicas sets the application's replica count (the memory backend is refused
// above one).
func (b *OpenBuilder) Replicas(n int) *OpenBuilder { b.replicas = n; return b }

// WithOptions narrows the NATS Open (a test uses WithReplicas(1) against a
// single-node server).
func (b *OpenBuilder) WithOptions(opts ...commandnats.Option) *OpenBuilder { b.opts = opts; return b }

// Apply opens the transport from the environment and registers its lifecycle.
func (b *OpenBuilder) Apply() (command.Transport, error) {
	setup, err := commandnats.OpenFromEnv(b.scope, b.replicas, b.opts...)
	if err != nil {
		return nil, err
	}
	if setup.Conn == nil {
		return setup.Transport, nil
	}
	if t, ok := setup.Transport.(*commandnats.Transport); ok && len(t.Retired) > 0 {
		ctrl.Log.WithName("command-transport").Info("deleted the streams of the earlier log-based bus", "streams", t.Retired)
	}
	if err := b.mgr.AddReadyzCheck("command-transport", func(req *http.Request) error { return setup.Conn.Reachable(req.Context()) }); err != nil {
		return nil, fmt.Errorf("registering the command transport's readiness check: %w", err)
	}
	if sweep := setup.Sweep(); sweep != nil {
		if err := b.mgr.Add(nonLeaderRunnable(func(ctx context.Context) error { sweep(ctx); return nil })); err != nil {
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
