package handler

import (
	"context"
	"encoding/json"

	corev1 "k8s.io/api/core/v1"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/contract"
)

// Release answers a ReleaseIfDraining: it reads the conversation and decodes the
// pod the caller holds, and asks the Drain rule.
func (d *Drain) Release(ctx context.Context, c contract.ReleaseIfDraining) (contract.DrainReleased, error) {
	if !d.Enabled {
		return contract.DrainReleased{}, nil
	}
	var pod corev1.Pod
	if err := json.Unmarshal(c.Pod, &pod); err != nil {
		return contract.DrainReleased{}, kernel.RefuseWrapped(kernel.CodeInvalidCommand, "decode the pod", err)
	}
	conv, _, err := d.Conversations.Get(ctx, state.Key(c.Conversation))
	if err != nil {
		return contract.DrainReleased{}, kernel.RefuseWrapped(kernel.CodeNotFound, "read conversation "+c.Conversation, err)
	}
	released, err := d.ReleaseIfDraining(ctx, &conv, &pod)
	return contract.DrainReleased{Released: released}, err
}
