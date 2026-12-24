package main

import (
	ctrl "sigs.k8s.io/controller-runtime"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	commandnats "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command-nats"
	ctrlruntime "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-ctrlruntime"
)

// managerReplicasEnv names this release's manager replica count. The chart
// wires it from .Values.replicas, the SAME value that sets the Deployment's
// spec.replicas. Unset (a direct run, outside the chart) defaults to one.
const managerReplicasEnv = "MANAGER_REPLICAS"

func managerReplicas() int { return envInt(managerReplicasEnv, 1) }

// newCommandTransport opens the transport and registers its lifecycle. The
// generic mechanics live in the library; only this release's replica count and
// any extra NATS options (a test's single-node replicas) are the manager's own.
func newCommandTransport(mgr ctrl.Manager, namespace string, natsOptions ...commandnats.Option) (command.Transport, error) {
	return ctrlruntime.Open(mgr).Scope(namespace).Replicas(managerReplicas()).WithOptions(natsOptions...).Apply()
}
