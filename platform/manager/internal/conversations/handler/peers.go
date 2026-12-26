package handler

import (
	"context"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	runtimescontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/contract"
	wiringcontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
)

// Peers is how the module reaches the modules around it: the shared command
// and query processors, and the contracts they answer. It is the only place the
// handler names another module's behaviour, and it names the contract alone.
// Every call is a synchronous Send or Ask, so the caller cannot tell the other
// module's handler runs in this process.
type Peers struct {
	Commands *command.Processor
	Queries  *query.Processor
}

func ask[Q, D any](ctx context.Context, p *query.Processor, q Q) (D, error) {
	resp, err := query.ExecuteWithContext[Q, D](p, ctx, q)
	if err != nil {
		var zero D
		return zero, fmt.Errorf("ask %T: %w", q, err)
	}
	return resp.Data, nil
}

func send[C, R any](ctx context.Context, p *command.Processor, c C) (R, error) {
	r, err := command.SendWithContext[C, R](p, ctx, c)
	if err != nil {
		var zero R
		return zero, fmt.Errorf("send %T: %w", c, err)
	}
	return r, nil
}

// ParseAddressing reads a chat text for the addressed form. A wiring module
// that cannot answer reads as "not a command".
func (p Peers) ParseAddressing(ctx context.Context, text string) wiringcontract.Addressing {
	out, err := ask[wiringcontract.ParseAddressing, wiringcontract.Addressing](ctx, p.Queries, wiringcontract.ParseAddressing{Text: text})
	if err != nil {
		log.FromContext(ctx).Error(err, "parse a chat text")
		return wiringcontract.Addressing{}
	}
	return out
}

// ExpectedRefs names what a pod's specs will ask the kubelet to resolve.
func (p Peers) ExpectedRefs(ctx context.Context, q wiringcontract.ExpectedRefs) (wiringcontract.ExpectedRefsNamed, error) {
	return ask[wiringcontract.ExpectedRefs, wiringcontract.ExpectedRefsNamed](ctx, p.Queries, q)
}

// Backend resolves the execution backend of a conversation, by its ID.
func (p Peers) Backend(ctx context.Context, conversationID string) (runtimescontract.Backend, error) {
	return ask[runtimescontract.ResolveRuntime, runtimescontract.Backend](ctx, p.Queries, runtimescontract.ResolveRuntime{ConversationID: conversationID})
}

// SnapshotExecution resolves a capability's execution wiring into what a new
// conversation freezes.
func (p Peers) SnapshotExecution(ctx context.Context, q runtimescontract.SnapshotExecution) (runtimescontract.ExecutionSnapshot, error) {
	return ask[runtimescontract.SnapshotExecution, runtimescontract.ExecutionSnapshot](ctx, p.Queries, q)
}

// CompileBound compiles the MCPConfigs a conversation's wiring bound.
func (p Peers) CompileBound(ctx context.Context, refs []string) (runtimescontract.CompiledMCP, error) {
	return ask[runtimescontract.CompileBound, runtimescontract.CompiledMCP](ctx, p.Queries, runtimescontract.CompileBound{MCPConfigs: refs})
}

// BuildPod renders the runtime pod of a conversation.
func (p Peers) BuildPod(ctx context.Context, q runtimescontract.BuildPod) (runtimescontract.PodBuilt, error) {
	return ask[runtimescontract.BuildPod, runtimescontract.PodBuilt](ctx, p.Queries, q)
}

// ClassifyPod reads a runtime pod's own status.
func (p Peers) ClassifyPod(ctx context.Context, pod *corev1.Pod, deadline time.Duration, now time.Time) (runtimescontract.PodClassification, error) {
	raw, err := podJSON(pod)
	if err != nil {
		return runtimescontract.PodClassification{}, err
	}
	return ask[runtimescontract.ClassifyPod, runtimescontract.PodClassification](ctx, p.Queries,
		runtimescontract.ClassifyPod{Pod: raw, Deadline: deadline, Now: now})
}

// startBackoffReadFallback is the wait used when the backoff query itself
// fails. It mirrors the runtimes base floor so a failing read never drops the
// wait to zero and hot-loops a conversation whose starts are failing.
const startBackoffReadFallback = 30 * time.Second

// StartBackoff is how long a conversation waits after consecutive start
// failures.
func (p Peers) StartBackoff(ctx context.Context, failures int32) time.Duration {
	out, err := ask[runtimescontract.StartBackoff, runtimescontract.StartBackoffWait](ctx, p.Queries, runtimescontract.StartBackoff{Failures: failures})
	if err != nil {
		log.FromContext(ctx).Error(err, "read the start backoff")
		return startBackoffReadFallback
	}
	return out.Wait
}

// ReleaseIfDraining releases an idle runtime pod from a node going down.
func (p Peers) ReleaseIfDraining(ctx context.Context, conversation string, pod *corev1.Pod) (bool, error) {
	raw, err := podJSON(pod)
	if err != nil {
		return false, err
	}
	out, err := send[runtimescontract.ReleaseIfDraining, runtimescontract.DrainReleased](ctx, p.Commands,
		runtimescontract.ReleaseIfDraining{Conversation: conversation, Pod: raw})
	return out.Released, err
}

// FanOutThread enqueues every thread entry the named conversation owes and
// names the channels still owed a run reply.
func (p Peers) FanOutThread(ctx context.Context, conversation string) (map[string]bool, error) {
	out, err := send[channelscontract.FanOutThread, channelscontract.ThreadFannedOut](ctx, p.Commands,
		channelscontract.FanOutThread{Conversation: conversation})
	owed := make(map[string]bool, len(out.Owed))
	for _, ch := range out.Owed {
		owed[ch] = true
	}
	return owed, err
}

// DeleteOpPending asks whether a thread's delete-conversation op is still
// queued.
func (p Peers) DeleteOpPending(ctx context.Context, conversation, conversationID, channel string) bool {
	out, err := ask[channelscontract.DeleteOpPending, channelscontract.DeleteOpPendingAnswer](ctx, p.Queries,
		channelscontract.DeleteOpPending{Conversation: conversation, ConversationID: conversationID, Channel: channel})
	return err == nil && out.Pending
}

// Enqueue queues one op on a Channel, fire-and-forget: a refusal is logged and
// never fails the lifecycle step that asked.
func (p Peers) Enqueue(ctx context.Context, op channelscontract.EnqueueOp) {
	if _, err := send[channelscontract.EnqueueOp, channelscontract.OpEnqueued](ctx, p.Commands, op); err != nil {
		log.FromContext(ctx).Error(err, "enqueue a channel op", "kind", op.Kind, "channel", op.Channel)
	}
}

// Detail is the words a failed Ask or Send carries: the library wraps a
// handler's error, and a condition or a log line quotes the original.
func Detail(err error) string {
	var qe *cqrs.Error
	if errors.As(err, &qe) && qe.Detail != "" {
		return qe.Detail
	}
	return err.Error()
}

// Snapshot resolves a capability's execution wiring into what a new
// conversation freezes (runtimes' SnapshotExecution): the runtime name, the
// service account where the capability named one, and the claim of each volume.
// pipeline is the ROUTE's name, because persistence claims are named after it.
func (p Peers) Snapshot(ctx context.Context, pipeline string, capability agentopsv1alpha1.AgentCapabilitySpec) (runtimescontract.ExecutionSnapshot, error) {
	q := runtimescontract.SnapshotExecution{
		Pipeline: pipeline, ProfileName: capability.ProfileName(), ServiceAccountName: capability.ServiceAccountName,
	}
	if capability.RuntimeRef != nil {
		q.RuntimeRef = capability.RuntimeRef.Name
	}
	if per := capability.Persistence; per != nil {
		q.Context, q.Workspace = bindingOf(per.Context), bindingOf(per.Workspace)
	}
	return p.SnapshotExecution(ctx, q)
}

func bindingOf(b *agentopsv1alpha1.PersistenceBinding) *runtimescontract.PersistenceBinding {
	if b == nil {
		return nil
	}
	return &runtimescontract.PersistenceBinding{ClaimName: b.ClaimName, VolumeName: b.VolumeName}
}
