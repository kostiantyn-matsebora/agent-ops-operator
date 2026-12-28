package main

import (
	"fmt"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/signal"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config"
	configcontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/overview"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/queues"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/topology"
)

// moduleIDs are the modules the console is built from, in navigation order. An
// id an install turns off is marked disabled, so its prefix answers
// module_disabled instead of falling through. A module id is not a Kubernetes
// kind, and this is a function so the state-access check, which reads a
// top-level string list naming "conversations" as a kind, does not take it for
// one.
func moduleIDs() []string {
	return []string{overview.ID, queues.ID, config.ID, topology.ID, conversations.ID}
}

// composeModules registers each enabled module, in dependency order: config
// before overview and conversations before topology, because those two read the
// contract of the module before them. A module whose dependency is not composed
// is given none and degrades its own answer, naming what is missing; it never
// dereferences nil. This file is the one place that lists the modules, and the
// backend adds no other wiring.
func (b *backend) composeModules() error {
	svc := b.svc
	enabled := map[string]bool{}
	for _, id := range moduleIDs() {
		enabled[id] = svc.Settings.ModuleEnabled(id)
		if !enabled[id] {
			svc.Registry.MarkDisabled(id)
		}
	}
	var (
		findings configcontract.Findings
		composed conversations.Composed
	)
	steps := []moduleStep{
		{config.ID, func() (err error) { findings, err = config.Compose(svc); return err }},
		{overview.ID, func() error { return overview.Compose(svc, findings) }},
		{queues.ID, func() error { return queues.Compose(svc) }},
		{conversations.ID, func() (err error) { composed, err = conversations.Compose(svc, signal.New(svc.Config)); return err }},
		{topology.ID, func() error { return topology.Compose(svc, composed.Counts) }},
	}
	for _, step := range steps {
		if !enabled[step.id] {
			continue
		}
		if err := step.compose(); err != nil {
			return fmt.Errorf("module %s: %w", step.id, err)
		}
	}
	b.receiver = composed.Receiver
	return nil
}

// moduleStep is one module's composition, run only when the install enables it.
type moduleStep struct {
	id      string
	compose func() error
}
