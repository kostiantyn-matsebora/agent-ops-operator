package handler

import (
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/adapterkit"
)

// Status records an adapter's report on a Channel it serves as the Channel's
// Ready condition.
type Status struct {
	// Client patches the status; Reader reads the Channel strongly.
	Client    client.Client
	Reader    client.Reader
	Namespace string
}

// Set patches one Ready condition onto the named Channel.
func (h *Status) Set(ctx context.Context, c contract.SetChannelStatus) (contract.ChannelStatusSet, error) {
	var ch agentopsv1alpha1.Channel
	if err := h.Reader.Get(ctx, types.NamespacedName{Namespace: h.Namespace, Name: c.Channel}, &ch); err != nil {
		return contract.ChannelStatusSet{}, fmt.Errorf("get channel %s: %w", c.Channel, err)
	}
	cond := adapterkit.ReadyReport{Ready: c.Ready, Reason: c.Reason, Message: c.Message}.Condition()
	if err := adapterkit.PatchReady(ctx, h.Client, &ch, &ch.Status.Conditions, cond); err != nil {
		return contract.ChannelStatusSet{}, err
	}
	return contract.ChannelStatusSet{}, nil
}
