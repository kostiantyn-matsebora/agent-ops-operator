package handler

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/domain/storagebreaker"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler/dispatch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/capspec"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/claimants"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/tracehub"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// Work serves the runtime pods' side of a conversation — the work a pod claims
// (GET /work), the report it makes when a unit finishes (POST /work/done), the
// context sidecar's operations (POST /work/context) — and runs the conversation
// verbs (close, exit, reopen, delete, reset-context) the "conv" queue carries.
type Work struct {
	Client client.Client
	Reader client.Reader
	// Conversations, Runs and Blobs are the conversation record, its run history
	// and the queued payloads kept out of line.
	Conversations state.Collection[state.ConversationRecord]
	Runs          state.Appended[state.ConversationRecord, state.Run]
	Blobs         state.Blobs
	// Inputs is the conversations' input queue GET /work claims from and POST
	// /work/done settles.
	Inputs *inputqueue.Queue
	// Namespaces places every wiring read (control) and pod read (conversations).
	Namespaces kernel.Namespaces
	// Activity records the hops; nil is inert.
	Activity *activity.Log
	// Router closes, releases, reopens and deletes conversations.
	Router *Router
	// StorageBreaker is the install-wide judgement about context storage, shared
	// with the reconciler. Nil builds one lazily.
	StorageBreaker *storagebreaker.Breaker
	// Commands is the shared processor the budget edge escalates through.
	Commands *command.Processor
	// Queries is the shared processor the runtime resolution is asked of.
	Queries *query.Processor
	// Ops carries a notice to each bound thread; nil skips them.
	Ops *Outbox
	// Trace is the live trace fan-out POST /work/trace forwards an accepted
	// event to (runtime-trace design D3). Nil skips the forward: no
	// subscriber, no cost beyond the check.
	Trace *tracehub.Hub

	breakerOnce sync.Once
}

// breaker lazily builds the storage breaker, so a zero-valued Work (tests)
// works without wiring one. When the manager wires a shared instance, this
// returns that instance and both edges — reports and provisioning — feed it.
func (s *Work) breaker() *storagebreaker.Breaker {
	s.breakerOnce.Do(func() {
		if s.StorageBreaker == nil {
			s.StorageBreaker = storagebreaker.New()
		}
	})
	return s.StorageBreaker
}

// ---- work dispatch ----------------------------------------------------------

func (s *Work) resolvePayload(ctx context.Context) dispatch.PayloadResolver {
	return func(item state.InputItem) (string, error) {
		if item.PayloadRef == "" {
			return item.Payload, nil
		}
		blob, err := s.Blobs.Get(ctx, item.PayloadRef)
		if err != nil {
			return "", err
		}
		return blob.Payload, nil
	}
}

// effectiveTooling resolves the wiring's half of the conversation's tool
// access from the MCPToolsets it bound, together with the mode that composes it
// with the agent definition's own tools in the runtime. The profile contributes
// nothing — capabilities live only on the Pipeline. A ref that no longer
// resolves fails the dispatch and is recorded on the conversation, never
// degraded to partial tooling.
func (s *Work) effectiveTooling(ctx context.Context, conv *state.ConversationRecord) (dispatch.Tooling, error) {
	byRef, err := s.resolveToolsets(ctx, conv, conv.Toolsets)
	if err != nil {
		return dispatch.Tooling{}, err
	}
	return dispatch.Tooling{
		AllowedTools: capspec.EffectiveAllowedTools(byRef),
		Mode:         capspec.ToolsModeOfRecord(conv.Toolsets),
	}, nil
}

// resolveToolsets reads a binding's MCPToolsets in ref order.
func (s *Work) resolveToolsets(ctx context.Context, conv *state.ConversationRecord,
	binding *state.ToolsetBinding) ([][]string, error) {

	if binding == nil {
		return nil, nil
	}
	byRef := make([][]string, 0, len(binding.Refs))
	for _, ref := range binding.Refs {
		var ts agentopsv1alpha1.MCPToolset
		if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: ref}, &ts); err != nil {
			err = fmt.Errorf("bound MCPToolset %q: %w", ref, err)
			s.setToolingCondition(ctx, conv, "ToolsetUnresolved", err.Error())
			return nil, err
		}
		byRef = append(byRef, ts.Spec.Tools)
	}
	return byRef, nil
}

// setToolingCondition surfaces a binding failure on the conversation so it is
// visible in `kubectl describe` rather than only in manager logs.
func (s *Work) setToolingCondition(ctx context.Context, conv *state.ConversationRecord, reason, message string) {
	_ = state.Patch(ctx, s.Conversations, conv, func(r *state.ConversationRecord) {
		r.SetCondition(state.Condition{
			Type: ConditionToolingResolved, Status: state.ConditionFalse,
			Reason: reason, Message: message,
		})
	})
}

// conversationByID resolves /work's convo= strictly by the runtime's own
// CONVO_ID (conversation-identity Decision 1/7), never by the display Name a
// reused name could share with an unrelated, later conversation. The runtime
// pod is handed its CONVO_ID once, at creation (podspec.go), and echoes it
// back on every poll for the rest of its life — a Name-keyed lookup here
// would let a pod outlive its own Conversation's deletion and recreation
// under the same name, and start polling a stranger's work queue.
//
// List has no revision, so this is Get's own compare-and-swap lookup done in
// two steps: resolve the id to the record's current Name, then Get that Name
// for the Revision the caller's own Update below is conditioned on.
func (s *Work) conversationByID(ctx context.Context, id string) (state.ConversationRecord, state.Revision, error) {
	matches, err := s.Conversations.List(ctx, state.ByID, id)
	if err != nil {
		return state.ConversationRecord{}, "", err
	}
	if len(matches) == 0 {
		return state.ConversationRecord{}, "", fmt.Errorf("conversation id %q: %w", id, state.ErrNotFound)
	}
	return s.Conversations.Get(ctx, state.Key(matches[0].Name))
}

// anyChatChannel reports whether at least one named Channel resolves to an
// adapter. A dangling ref counts as chat-less.
func (s *Work) anyChatChannel(ctx context.Context, refs []string) bool {
	for _, ref := range refs {
		var ch agentopsv1alpha1.Channel
		if err := s.Client.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: ref}, &ch); err == nil && ch.Spec.Adapter != "" {
			return true
		}
	}
	return false
}

// workRecheck is how long a poll waits before looking at a conversation that
// could not be served again: closed, held for an outage, run in flight. An
// input arriving on the queue does not wait for it — the claim returns the
// moment one is published.
const workRecheck = 2 * time.Second

// minClaimWait is the least a claim of the queue is given, so a poll that asks
// for no wait still takes an input that is already there.
const minClaimWait = 500 * time.Millisecond

// tryDispatch serves one poll of GET /work: the next unit of the conversation,
// or none. The conversation's own key of the input queue is claimed, waiting up
// to wait for an input to arrive.
func (s *Work) tryDispatch(ctx context.Context, conversationID, podName string, wait time.Duration) (dispatch.WorkUnit, bool, error) {
	noWork := dispatch.WorkUnit{}
	conv, _, err := s.conversationByID(ctx, conversationID)
	if err != nil {
		return noWork, false, err
	}
	if !s.mayDispatch(ctx, &conv) {
		return noWork, false, nil
	}
	setup, err := s.prepareDispatch(ctx, &conv)
	if err != nil || setup.held {
		return noWork, false, err
	}
	if s.Inputs == nil || conv.Inflight != nil {
		return noWork, false, nil
	}
	return s.dispatchQueued(ctx, conversationID, podName, wait)
}

// dispatchQueued claims the conversation's next input from the queue and builds
// its unit. The conversation is read again after the claim, which can have
// waited a long time: a conversation closed, held or already running meanwhile
// gets the input put back, not run.
func (s *Work) dispatchQueued(ctx context.Context, conversationID, podName string, wait time.Duration) (dispatch.WorkUnit, bool, error) {
	noWork := dispatch.WorkUnit{}
	conv, _, err := s.conversationByID(ctx, conversationID)
	if err != nil {
		return noWork, false, err
	}
	claimed, err := s.claimInput(ctx, &conv, podName, wait)
	if errors.Is(err, inputqueue.ErrNothing) {
		return noWork, false, nil
	}
	if err != nil {
		return noWork, false, err
	}
	unit, served, err := s.startQueuedRun(ctx, conversationID, podName, claimed)
	if err != nil || !served {
		s.holdClaim(ctx, claimed, "the input was not dispatched")
		return noWork, false, err
	}
	return unit, true, nil
}

// claimInput waits on the conversation's own key of the input queue.
func (s *Work) claimInput(ctx context.Context, conv *state.ConversationRecord, podName string, wait time.Duration) (inputqueue.Claimed, error) {
	wait = max(wait, minClaimWait)
	cctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	return s.Inputs.Claim(cctx, conv.Name, workConsumer(podName))
}

// workConsumer names a claim's holder after the pod that polled.
func workConsumer(podName string) string {
	if podName == "" {
		return "work"
	}
	return "work:" + podName
}

// startQueuedRun builds the unit of a claimed input and records the run on the
// conversation. served is false, with no error, when the conversation may not
// run it now.
func (s *Work) startQueuedRun(ctx context.Context, conversationID, podName string, claimed inputqueue.Claimed) (dispatch.WorkUnit, bool, error) {
	noWork := dispatch.WorkUnit{}
	conv, _, err := s.conversationByID(ctx, conversationID)
	if err != nil {
		return noWork, false, err
	}
	if conv.Inflight != nil || !s.mayDispatch(ctx, &conv) {
		return noWork, false, nil
	}
	setup, err := s.prepareDispatch(ctx, &conv)
	if err != nil || setup.held {
		return noWork, false, err
	}
	unit, err := dispatch.NextInput(&conv, claimed.Item, dispatch.UnitInputs{
		Profile: &setup.profile, Tools: setup.tools, Resolve: s.resolvePayload(ctx), Now: time.Now(), ContextID: setup.contextID,
	})
	if err != nil {
		return noWork, false, err
	}
	inflight := state.InflightRun{
		RunID: unit.RunID, TaskUID: claimed.TaskUID, ClaimToken: claimed.ClaimToken, DispatchedAt: time.Now().UTC(),
	}
	if err := s.recordQueuedRun(ctx, conv.Name, inflight, podName); err != nil {
		return noWork, false, err
	}
	s.emitRunDispatched(ctx, &conv, unit.RunID, 1, setup.profile.Name)
	return unit, true, nil
}

// recordQueuedRun writes the current run on the conversation. The claim is what
// makes the run exclusive, so this is a plain read-modify-write, never a
// compare-and-swap that a racing record write could lose.
func (s *Work) recordQueuedRun(ctx context.Context, name string, inflight state.InflightRun, podName string) error {
	_, err := state.Mutate(ctx, s.Conversations, state.Key(name), func(c *state.ConversationRecord) error {
		now := inflight.DispatchedAt
		c.Inflight = &inflight
		c.Phase = state.PhaseWorking
		c.LastActivity = &now
		if podName != "" {
			c.RuntimePod = podName
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("record the run %s of %q: %w", inflight.RunID, name, err)
	}
	return nil
}

// holdClaim puts a claimed input back, to be handed out again after its delay.
// It never fails the request it ends: an input that cannot be put back is
// redelivered when its lease lapses.
func (s *Work) holdClaim(ctx context.Context, claimed inputqueue.Claimed, reason string) {
	if err := s.Inputs.Hold(context.WithoutCancel(ctx), claimed.TaskUID, claimed.ClaimToken, reason); err != nil {
		log.FromContext(ctx).Error(err, "putting a claimed input back", "task", claimed.TaskUID)
	}
}

// dispatchSetup is what a dispatch needs resolved before it asks for the next
// unit. held means the work must wait and nothing is dispatched.
type dispatchSetup struct {
	profile   agentopsv1alpha1.AgentProfile
	tools     dispatch.Tooling
	contextID string
	held      bool
}

// prepareDispatch resolves the profile, the tooling and the context handle.
func (s *Work) prepareDispatch(ctx context.Context, conv *state.ConversationRecord) (dispatchSetup, error) {
	var setup dispatchSetup
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: conv.ProfileRef}, &setup.profile); err != nil {
		return setup, fmt.Errorf("get agent profile %s: %w", conv.ProfileRef, err)
	}
	tools, err := s.effectiveTooling(ctx, conv)
	if err != nil {
		return setup, err
	}
	setup.tools = tools
	setup.contextID, err = s.continuationContextID(ctx, conv)
	if err != nil {
		return setup, err
	}
	// While contexts are unreachable across the install, dispatching a
	// continuation only reproduces the failure and spends the message. Hold it:
	// the input stays pending and goes out with its context once the store
	// answers again. A conversation with nothing to continue is unaffected.
	if setup.contextID != "" {
		open, _ := s.breaker().Open()
		setup.held = open
	}
	return setup, nil
}

// mayDispatch reports whether the conversation may be handed work at all.
func (s *Work) mayDispatch(ctx context.Context, conv *state.ConversationRecord) bool {
	// A closed conversation is inert: it serves no work. A pod still polling
	// after /close landed, with an input queued before it, would otherwise be
	// handed that input, and the dispatch would write Working over Closed.
	// Closed is sticky until an explicit reopen, so the conversation never
	// reads Closed again and its pod runs on until its idle timeout (the
	// TestReplicasTwoDeliversEveryConsoleThread failure on manager-v0.65.0).
	if conv.Phase == state.PhaseClosed {
		return false
	}
	// pending-topic gate: a channel-bound conversation waits until AT LEAST ONE
	// thread binding exists before its first unit dispatches (waiting for all
	// would deadlock on one broken channel; late topics catch up). Dangling
	// channelRefs stay chat-less. Delivery itself needs no channel lookup — the
	// operator routes every result to the bound channels after /work/done.
	return len(conv.Threads) > 0 || !s.anyChatChannel(ctx, conv.ChannelRefs)
}

// continuationContextID is the context handle a dispatch may promise to
// continue, or "".
//
// Continuity is PROMISED ONLY WHERE IT IS POSSIBLE. A runtime that keeps
// context on its context volume, in a deployment providing none, can never
// continue anything — the pod exits on its idle timeout and takes the context
// with it. Withholding the handle makes that conversation single-run by
// declaration: it answers each message fresh and says so, instead of failing
// every follow-up for a configuration the operator deliberately chose.
func (s *Work) continuationContextID(ctx context.Context, conv *state.ConversationRecord) (string, error) {
	backend, err := s.peers().Backend(ctx, conv.ID)
	if err != nil {
		return "", err
	}
	if !backend.ContinuityPossible {
		return "", nil
	}
	return conv.ContextID(), nil
}

// emitRunDispatched records the dispatch on the activity feed.
func (s *Work) emitRunDispatched(ctx context.Context, conv *state.ConversationRecord, runID string, inputs int, profileName string) {
	pipeline := s.pipelineName(ctx, conv)
	s.Activity.Emit(activity.Event{
		Kind:     activity.KindRunDispatched,
		From:     s.originNode(pipeline, conv.Name),
		To:       activity.Node(activity.NodeRuntime, s.runtimeName(ctx, conv)),
		Pipeline: pipeline, Conversation: conv.Name, RunID: runID,
		Detail: fmt.Sprintf("%d input(s) to %s", inputs, profileName),
	})
}

// pipelineName attributes a conversation to its originating pipeline, or "" when
// the wiring is ambiguous. INFERRED from materialized bindings — a Conversation
// records no pipelineRef — so a blank answer is the honest one and never a
// guess. Telemetry labelling only; nothing routes on it.
func (s *Work) pipelineName(ctx context.Context, conv *state.ConversationRecord) string {
	if p := claimants.PipelineForConversation(ctx, s.Client, s.Namespaces.Control, conv); p != nil {
		return p.Name
	}
	return ""
}

// originNode names the graph node a conversation's work flows from: its
// pipeline when attribution succeeded, the conversation itself when it did not.
// Falling back to the conversation keeps the hop renderable without inventing an
// edge from a pipeline that may not be the one that ran it.
func (s *Work) originNode(pipeline, conversation string) *activity.NodeRef {
	if pipeline != "" {
		return activity.Node(activity.NodePipeline, pipeline)
	}
	return activity.Node(activity.NodeConversation, conversation)
}

// runtimeName names the AgentRuntime a CONVERSATION executes on, for telemetry
// attribution. It follows the pod builder's own chain — the conversation's
// snapshot, then the deprecated profile ref, then "default" — because a graph
// edge naming a different runtime than the pod ran on is worse than no edge.
func (s *Work) runtimeName(ctx context.Context, conv *state.ConversationRecord) string {
	if conv != nil && conv.RuntimeRef != "" {
		return conv.RuntimeRef
	}
	if conv != nil && conv.ProfileRef != "" {
		var profile agentopsv1alpha1.AgentProfile
		if err := s.Client.Get(ctx, types.NamespacedName{
			Namespace: s.Namespaces.Control, Name: conv.ProfileRef}, &profile); err == nil {
			if name := profileRuntimeName(&profile); name != "" {
				return name
			}
		}
	}
	return s.defaultRuntimeName(ctx)
}

// profileRuntimeName is the runtime a profile named before the Pipeline owned
// the choice — read for one release only, below every other source.
//
//nolint:staticcheck // the deprecated AgentProfile.spec.runtimeRef is honoured for one release
func profileRuntimeName(profile *agentopsv1alpha1.AgentProfile) string {
	if profile.Spec.RuntimeRef != nil {
		return profile.Spec.RuntimeRef.Name
	}
	return ""
}

func (s *Work) defaultRuntimeName(ctx context.Context) string {
	var rt agentopsv1alpha1.AgentRuntime
	if err := s.Client.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: "default"}, &rt); err == nil {
		return rt.Name
	}
	return "default"
}

// ---- channel adapter contract ----------------------------------------------

// peers is how the work service reaches the modules around it.
func (s *Work) peers() Peers { return Peers{Commands: s.Commands, Queries: s.Queries} }
