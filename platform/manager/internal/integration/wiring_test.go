package integration

import (
	"testing"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/controller"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/test/modtest"
)

// wiringDeps is the wiring module wired to the suite's API server, as
// cmd/manager wires it: the workspace-layout rule handed in, one namespace
// for control and conversations unless a test splits them.
func wiringDeps(conversations string) wiring.Deps {
	return wiring.Deps{
		Client:          k8sClient,
		Reader:          k8sClient,
		Namespaces:      kernel.Namespaces{Control: ns, Conversations: conversations},
		WorkspaceLayout: controller.WorkspaceLayoutProblem,
	}
}

// wiringHost composes the wiring module alone over the memory bus, the way
// the module start harness does, so a test drives its reconcile commands
// without a manager running.
func wiringHost(t *testing.T, conversations string) *modtest.Host {
	t.Helper()
	h := modtest.New(t)
	h.Compose(wiring.Name, wiring.Entry(wiringDeps(conversations)))
	return h
}

func sendReconcilePipeline(t *testing.T, conversations, name string) {
	t.Helper()
	h := wiringHost(t, conversations)
	if _, err := modtest.Send[contract.ReconcilePipeline, contract.ReconcileResult](h, wiring.Name,
		contract.ReconcilePipeline{Name: name, Namespace: ns}); err != nil {
		t.Fatal(err)
	}
}

func sendReconcileCapability(t *testing.T, name string) {
	t.Helper()
	h := wiringHost(t, ns)
	if _, err := modtest.Send[contract.ReconcileAgentCapability, contract.ReconcileResult](h, wiring.Name,
		contract.ReconcileAgentCapability{Name: name, Namespace: ns}); err != nil {
		t.Fatal(err)
	}
}

// wiringQueries is a query processor with the wiring module's queries
// registered, for an API server whose routes ask the module.
func wiringQueries() *query.Processor {
	queries := query.NewProcessor()
	env := module.Env{Commands: command.NewProcessor(nil), Queries: queries}
	if _, err := wiring.Entry(wiringDeps(ns))(env); err != nil {
		panic(err)
	}
	return queries
}
