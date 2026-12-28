// Package summary is the overview module's one query for the installation at a
// glance: counts, workloads, runtimes, adapters and every problem.
package summary

import (
	"context"
	"errors"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	configcontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/overview/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/overview/domain"
)

// statusTimeout bounds the manager's /status read, so one slow upstream cannot
// hold the whole page.
const statusTimeout = 5 * time.Second

// Cluster reads the cached objects.
type Cluster interface {
	List(kind string) []*kernel.Object
	Synced(kind string) bool
}

// Manager reads the manager's own state.
type Manager interface {
	Status(ctx context.Context) (*kernel.ManagerStatus, error)
}

// Stream reads the health of the activity connection.
type Stream interface {
	Health() kernel.StreamHealth
}

// Handler answers the overview query.
type Handler struct {
	namespace string
	cluster   Cluster
	manager   Manager
	stream    Stream
	// findings is the config module's contract, nil when that module is not
	// composed.
	findings configcontract.Findings
}

// New builds the handler. findings may be nil.
func New(namespace string, cluster Cluster, manager Manager, stream Stream, findings configcontract.Findings) *Handler {
	return &Handler{namespace: namespace, cluster: cluster, manager: manager, stream: stream, findings: findings}
}

// Handle builds the overview.
func (h *Handler) Handle(ctx context.Context) contract.Overview {
	out := contract.Overview{
		Namespace: h.namespace,
		Stream:    h.stream.Health(),
		Counts:    map[string]int{},
		Synced:    map[string]bool{},
	}
	h.readManager(ctx, &out)
	kinds := append(append([]string{}, core.ConfigurableKinds...), core.InstallKinds...)
	for _, k := range kinds {
		out.Counts[k] = len(h.cluster.List(k))
		out.Synced[k] = h.cluster.Synced(k)
	}
	out.Workloads = domain.Workloads(h.cluster.List(kernel.KindDeployments), h.cluster.List(kernel.KindPods))
	out.Runtimes = domain.Runtimes(h.cluster.List(kernel.KindAgentRuntimes))
	out.Adapters = domain.Adapters(
		domain.AdapterSet{Kind: kernel.KindChannelAdapters, Adapters: h.cluster.List(kernel.KindChannelAdapters), Served: h.cluster.List(kernel.KindChannels)},
		domain.AdapterSet{Kind: kernel.KindSignalAdapters, Adapters: h.cluster.List(kernel.KindSignalAdapters), Served: h.cluster.List(kernel.KindSignalSources)},
	)
	derived, err := h.derived()
	if errors.Is(err, core.ErrModuleAbsent) {
		var absent *core.AbsentError
		if errors.As(err, &absent) {
			out.Unavailable = append(out.Unavailable, absent.Module)
		}
	}
	out.Problems = domain.Problems(h.inventory(derived))
	return out
}

func (h *Handler) readManager(ctx context.Context, out *contract.Overview) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	st, err := h.manager.Status(ctx)
	if err != nil {
		out.ManagerError = err.Error()
		return
	}
	out.Manager = st
}

func (h *Handler) inventory(derived []contract.Problem) domain.Inventory {
	inv := domain.Inventory{
		Configurable: map[string][]*kernel.Object{},
		Kinds:        core.ConfigurableKinds,
		Pods:         h.cluster.List(kernel.KindPods),
		Derived:      derived,
	}
	for _, kind := range core.ConfigurableKinds {
		inv.Configurable[kind] = h.cluster.List(kind)
	}
	return inv
}

// derived reads the cross-object findings from the config module and presents
// them as problems of the derived source. A module that is not composed is
// refused with core.ErrModuleAbsent and the rollup goes without.
func (h *Handler) derived() ([]contract.Problem, error) {
	if h.findings == nil {
		return nil, core.Absent("config")
	}
	var out []contract.Problem
	for _, f := range h.findings.Findings() {
		out = append(out, contract.Problem{
			Kind: f.Kind, Name: f.Name, Type: f.Check,
			Reason: f.Reason, Message: f.Message, Source: contract.SourceDerived,
		})
	}
	return out, nil
}
