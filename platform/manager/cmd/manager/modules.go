package main

import (
	"context"
	"fmt"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
)

// composeModule runs one module's entry over env and hands each trigger it
// returned to the controller manager (design D8): a reconciler is attached
// through its SetupWithManager, so the manager's leader election gates it as
// it always did; any other trigger runs as a leader-gated runnable.
func composeModule(mgr ctrl.Manager, env module.Env, entry module.Entry) error {
	triggers, err := entry(env)
	if err != nil {
		return err
	}
	for _, t := range triggers {
		if a, ok := t.(module.Attacher); ok {
			if err := a.SetupWithManager(mgr); err != nil {
				return fmt.Errorf("attach %T: %w", t, err)
			}
			continue
		}
		if err := mgr.Add(manager.RunnableFunc(func(ctx context.Context) error { return t.Start(ctx) })); err != nil {
			return fmt.Errorf("run %T: %w", t, err)
		}
	}
	return nil
}
