package handler

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/dispatch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/domain"
)

// NodeUnschedulable reports whether a node is being taken out of service
// DELIBERATELY — cordoned, or tainted for maintenance (domain.NodeUnschedulable).
func NodeUnschedulable(node *corev1.Node) bool {
	if node.Spec.Unschedulable {
		return true
	}
	taints := make([]domain.Taint, 0, len(node.Spec.Taints))
	for _, t := range node.Spec.Taints {
		taints = append(taints, domain.Taint{Key: t.Key, Effect: string(t.Effect)})
	}
	return domain.MaintenanceTaint(taints)
}

// Drain releases an idle runtime pod from a node that is going down. See
// domain's drain note for what it does and does not claim.
type Drain struct {
	// Client reads the node and deletes the pod.
	Client client.Client
	// Recorder emits the release event. Nil disables it.
	Recorder record.EventRecorder
	// Conversations holds the record whose runtime pod is cleared.
	Conversations state.Collection[state.ConversationRecord]
	// EventRef names a conversation for the event.
	EventRef func(*state.ConversationRecord) *corev1.ObjectReference
	// Inputs is the conversations' input queue, which NeedsWorker reads.
	Inputs *inputqueue.Queue
	// Enabled is `rbac.drainAware`: off by default, because seeing a cordon at all
	// means reading nodes, and nodes are cluster-scoped.
	Enabled bool
}

// ReleaseIfDraining deletes a conversation's runtime pod when the node it sits
// on is going away and the conversation needs no worker.
//
// It reports whether the pod was released.
//
// The predicate is dispatch.NeedsWorker, SHARED with `/exit` and with idle
// eviction rather than restated. An inflight run keeps its pod for the reason
// `/exit` already refuses one: the replacement would get nothing from /work,
// idle out, be reaped as Succeeded, and re-run work that may already have acted.
// A node reboot is not a good enough reason to do that to a running agent —
// the eviction will take it anyway, and the sidecar's final checkpoint is what
// protects its context.
func (d *Drain) ReleaseIfDraining(ctx context.Context, conv *state.ConversationRecord, pod *corev1.Pod) (bool, error) {
	if !d.Enabled || pod.Spec.NodeName == "" {
		return false, nil
	}
	if dispatch.NeedsWorker(conv, dispatch.Queued(ctx, d.Inputs, conv.Name)) {
		return false, nil // busy: the drain may evict it, but we will not
	}
	node, draining, err := d.drainingNode(ctx, pod.Spec.NodeName)
	if err != nil || !draining {
		return false, err
	}
	return d.release(ctx, conv, pod, node)
}

// drainingNode reads the node a pod sits on and reports whether it is being
// taken out of service. A node that is gone is not draining.
func (d *Drain) drainingNode(ctx context.Context, name string) (*corev1.Node, bool, error) {
	var node corev1.Node
	if err := d.Client.Get(ctx, types.NamespacedName{Name: name}, &node); err != nil {
		// A node we cannot read is not evidence of a drain. Staying quiet is
		// right: the alternative is releasing pods across the install because
		// one RBAC rule is missing.
		if apierrors.IsNotFound(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read node %q: %w", name, err)
	}
	return &node, NodeUnschedulable(&node), nil
}

// release deletes the pod and clears the record's handle on it.
func (d *Drain) release(ctx context.Context, conv *state.ConversationRecord, pod *corev1.Pod, node *corev1.Node) (bool, error) {
	log.FromContext(ctx).Info("releasing an idle runtime pod ahead of a node going down",
		"conversation", conv.Name, "pod", pod.Name, "node", node.Name)
	if err := d.Client.Delete(ctx, pod, client.GracePeriodSeconds(0)); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("release pod %q: %w", pod.Name, err)
	}
	if d.Recorder != nil {
		d.Recorder.Event(d.EventRef(conv), corev1.EventTypeNormal, "RuntimeReleasedForDrain",
			"released idle runtime pod "+pod.Name+" because node "+node.Name+
				" is draining; the conversation and its context are untouched")
	}
	if conv.RuntimePod == "" {
		return true, nil
	}
	if err := state.Patch(ctx, d.Conversations, conv, func(c *state.ConversationRecord) { c.RuntimePod = "" }); err != nil {
		return true, fmt.Errorf("clear the runtime pod of conversation %q: %w", conv.Name, err)
	}
	return true, nil
}
