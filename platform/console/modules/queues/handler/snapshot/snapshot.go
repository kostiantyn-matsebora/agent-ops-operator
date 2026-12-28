// Package snapshot is the queues module's one query: both queues and the
// cooldowns, with every stuck row flagged.
//
// Two queues, deliberately kept apart. The WORK queue is conversations waiting
// for a runtime slot and inputs waiting behind an inflight run. The DELIVERY
// queue is channel ops waiting for an adapter, from the manager's /status ONLY:
// it is in-memory by design and appears in no Kubernetes object.
package snapshot

import (
	"context"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/queues/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/queues/domain"
)

// Timeout bounds the manager read, so one slow upstream cannot hold the page.
const Timeout = 5 * time.Second

// Cluster reads the cached objects.
type Cluster interface {
	List(kind string) []*kernel.Object
	Get(kind, name string) *kernel.Object
}

// Manager reads the manager's own state.
type Manager interface {
	Status(ctx context.Context) (*kernel.ManagerStatus, error)
}

// Handler answers the queues query.
type Handler struct {
	cluster Cluster
	manager Manager
	now     func() time.Time
}

// New builds the handler.
func New(cluster Cluster, manager Manager) *Handler {
	return &Handler{cluster: cluster, manager: manager, now: time.Now}
}

// Handle builds the snapshot.
func (h *Handler) Handle(ctx context.Context) contract.Queues {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	out := contract.Queues{Work: []contract.WorkRow{}, Delivery: []contract.DeliveryRow{}, Cooldowns: []kernel.CooldownStat{}}

	st, err := h.manager.Status(ctx)
	if err != nil {
		// The delivery queue exists ONLY in the manager's memory, so without
		// /status it is unavailable — reported as such rather than rendered
		// empty, which would read as "no ops pending".
		out.Error = err.Error()
	} else {
		h.applyStatus(&out, st)
	}
	atCeiling := domain.AtCeiling(out.Capacity.InUse, out.Capacity.Max)
	out.Work = domain.Work(h.cluster.List(kernel.KindConversations), h.cluster.List(kernel.KindPipelines), atCeiling, h.now())
	return out
}

func (h *Handler) applyStatus(out *contract.Queues, st *kernel.ManagerStatus) {
	out.Capacity.InUse, out.Capacity.Max, out.Capacity.Waiting =
		st.RuntimeSlots.InUse, st.RuntimeSlots.Max, st.RuntimeSlots.Waiting
	out.Members = &struct {
		InUse   int `json:"inUse"`
		Max     int `json:"max"`
		Waiting int `json:"waiting"`
	}{st.MemberSlots.InUse, st.MemberSlots.Max, st.MemberSlots.Waiting}
	out.Cooldowns = st.Cooldowns
	out.Delivery = domain.Delivery(st.Queues, h.adapterHealth)
}

func (h *Handler) adapterHealth(adapter string) kernel.Health {
	obj := h.cluster.Get(kernel.KindChannelAdapters, adapter)
	if obj == nil {
		return ""
	}
	health, _, _ := kernel.HealthOf(obj)
	return health
}
