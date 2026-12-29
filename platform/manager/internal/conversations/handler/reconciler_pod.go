package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/domain"

	runtimescontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/contract"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// settleRuntimePod reads the conversation's runtime pod and reconciles its
// lifecycle — reaping a failed, exited or never-started one, clearing the start
// backoff of one that started, releasing one on a draining node — and reports
// whether a pod still exists afterwards. Reaping an exited pod comes FIRST: it
// is what stops the conversation counting against the cap.
func (r *ConversationReconciler) settleRuntimePod(ctx context.Context, conv *state.ConversationRecord) (bool, error) {
	var pod corev1.Pod
	podName := kernel.PodName(conv.Name)
	if err := r.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Conversations, Name: podName}, &pod); err != nil {
		return false, nil
	}

	cls, err := r.peers().ClassifyPod(ctx, &pod, r.startDeadline(), time.Now())
	if err != nil {
		return true, fmt.Errorf("classify runtime pod %s: %w", pod.Name, err)
	}
	// Read before any reap decision: an outright-failed pod (an init
	// container exiting before the deadline) is reaped in the SAME tick its
	// reason first becomes known, and that reason is worth one hop either way
	// (activity-telemetry design D1).
	r.emitRuntimeWaiting(conv, pod.Name, cls.Failure)
	if exists, handled, reapErr := r.reapEndedPod(ctx, conv, &pod, cls); handled {
		r.forgetRuntimeWait(pod.Name)
		return exists, reapErr
	}
	if cls.Started {
		r.forgetRuntimeWait(pod.Name)
		if startErr := r.recordPodStarted(ctx, conv); startErr != nil {
			return true, startErr
		}
	}
	// A node on its way down: hand back the pod while the handing back is still
	// orderly, so the context volume detaches before the machine goes.
	released, err := r.peers().ReleaseIfDraining(ctx, conv.Name, &pod)
	if err != nil {
		return true, err
	}
	if released {
		conv.RuntimePod = ""
	}
	return !released, nil
}

// reapEndedPod reaps a pod that has ended or never started. handled reports
// the pod was one of those, with exists saying whether a pod still counts
// afterwards.
func (r *ConversationReconciler) reapEndedPod(ctx context.Context, conv *state.ConversationRecord, pod *corev1.Pod,
	cls runtimescontract.PodClassification) (exists, handled bool, err error) {
	// A Pod with RestartPolicy: Never fails OUTRIGHT the moment an init
	// container exits non-zero — the workspace-sync clone among them
	// (multi-repo-workspace design D9) — reaching phase Failed in seconds,
	// long before any start deadline. Routed through the SAME classification
	// and condition as an overdue pod rather than the silent "worker exited"
	// branch below: the agent container never ran, so this is a START
	// failure whose cause is the kubelet's own termination message, not an
	// ordinary crash with nothing more to say.
	if pod.Status.Phase == corev1.PodFailed && !cls.WorkerEverRan {
		return r.reapUnstarted(ctx, conv, pod, cls.Failure)
	}
	if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
		return false, true, r.deleteExitedPod(ctx, conv, pod)
	}

	// A pod that never STARTED is reaped too, and for the same reason the
	// exited one is: it holds a capacity slot it is not using. The difference
	// is that nothing used to reap it, so it held that slot forever — five of
	// them held an entire install for fifteen hours on 2026-08-20.
	//
	// It stays COUNTED until it is gone (liveRuntimePods is untouched):
	// un-counting a pod the cluster has not released is the invent-capacity
	// mistake, and would provision past the cap while the stuck pod still
	// exists. Deleting it is what frees the slot, through the DELETE watch that
	// already promotes the FIFO-first waiter.
	if cls.Overdue {
		return r.reapUnstarted(ctx, conv, pod, cls.Failure)
	}
	return true, false, nil
}

// reapUnstarted deletes a pod that never started. The pod still counts when
// the delete failed.
func (r *ConversationReconciler) reapUnstarted(ctx context.Context, conv *state.ConversationRecord, pod *corev1.Pod,
	fail runtimescontract.StartFailure) (exists, handled bool, err error) {
	if reapErr := r.reapUnstartedPod(ctx, conv, pod, fail); reapErr != nil {
		return true, true, reapErr
	}
	return false, true, nil
}

// deleteExitedPod deletes a worker that exited (idle TTL or crash); its
// inflight unit, if any, re-dispatches.
func (r *ConversationReconciler) deleteExitedPod(ctx context.Context, conv *state.ConversationRecord, pod *corev1.Pod) error {
	if err := r.Delete(ctx, pod); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete exited runtime pod %s: %w", pod.Name, err)
	}
	if conv.Inflight == nil && conv.RuntimePod == "" {
		return nil
	}
	return r.clearRun(ctx, conv)
}

// clearRun forgets the run a pod that is gone was serving: its input goes back
// on the queue to be handed out again after the queue's delay (a run with no
// pod would otherwise hold its input under the lease until it lapsed, an hour
// on), and the record stops naming the run and the pod.
func (r *ConversationReconciler) clearRun(ctx context.Context, conv *state.ConversationRecord) error {
	if inf := conv.Inflight; r.Inputs != nil && inf != nil && inf.TaskUID != "" {
		if err := r.Inputs.Hold(ctx, inf.TaskUID, inf.ClaimToken, "the runtime pod is gone"); err != nil {
			return fmt.Errorf("put back the input of run %s: %w", inf.RunID, err)
		}
	}
	return state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		c.Inflight = nil
		c.RuntimePod = ""
	})
}

// recordPodStarted clears the backoff of a pod that DID start and says so, so
// that a recovered conversation does not keep waiting out an interval it has
// already earned its way out of.
func (r *ConversationReconciler) recordPodStarted(ctx context.Context, conv *state.ConversationRecord) error {
	if err := r.clearRuntimeStartFailure(ctx, conv); err != nil {
		return err
	}
	// The provisioning edge's own success signal: this pod reaching
	// Running proves the volume attached. If it is the one canary
	// ProbeDue let through, that is proof enough on its own — it must
	// not wait on a run to report continuity, which is the reporting
	// edge's closing path, not this one.
	if r.StorageBreaker != nil && r.StorageBreaker.ConfirmProbe(conv.Name) {
		log.FromContext(ctx).Info("canary pod started; closing the storage breaker",
			"conversation", conv.Name)
	}
	return nil
}

// startDeadline is how long a runtime pod may sit without reaching Running.
func (r *ConversationReconciler) startDeadline() time.Duration {
	if r.RuntimeStartDeadline > 0 {
		return r.RuntimeStartDeadline
	}
	return runtimescontract.DefaultStartDeadline
}

// runtimeStartCooldown reports how much of the post-failure backoff is left.
// Derived from the failure count and the last failure stamp — never stored —
// so nothing can disagree about when the next attempt is due.
func (r *ConversationReconciler) runtimeStartCooldown(ctx context.Context, conv *state.ConversationRecord, now time.Time) time.Duration {
	last := conv.LastRuntimeStartFailure
	if last == nil || conv.RuntimeStartFailures <= 0 {
		return 0
	}
	elapsed := now.Sub(*last)
	if wait := r.peers().StartBackoff(ctx, conv.RuntimeStartFailures) - elapsed; wait > 0 {
		return wait
	}
	return 0
}

// reapUnstartedPod deletes a runtime pod that never started, records WHY on the
// conversation, and advances the backoff.
//
// The condition message carries the pod's own words. A message reading only
// "start deadline exceeded" would reproduce the very failure this exists to
// end: fifteen hours in which nothing said what was wrong.
func (r *ConversationReconciler) reapUnstartedPod(ctx context.Context, conv *state.ConversationRecord, pod *corev1.Pod,
	fail runtimescontract.StartFailure) error {
	logger := log.FromContext(ctx)
	logger.Info("reaping a runtime pod that never started",
		"conversation", conv.Name, "pod", pod.Name,
		"reason", fail.Reason, "storageAttributable", fail.Storage, "evidence", fail.Message)

	// GracePeriodSeconds(0), as every other runtime-pod release does: the pod
	// never started, so there is no process to drain — and a pod lingering
	// through a grace period is a pod still holding the slot this reap exists
	// to free.
	if err := r.Delete(ctx, pod, client.GracePeriodSeconds(0)); err != nil && !apierrors.IsNotFound(err) {
		return err //nolint:wrapcheck // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	}
	if r.Recorder != nil {
		r.Recorder.Event(r.eventRef(conv), corev1.EventTypeWarning, fail.Reason,
			"runtime pod "+pod.Name+" never started: "+fail.Message)
	}
	// ONLY a storage-attributable failure is evidence about storage. An
	// unschedulable pod or an unpullable image is a different fault, and
	// letting either open this breaker would hold every conversation in the
	// install for a reason that has nothing to do with storage.
	if fail.Storage && r.StorageBreaker != nil {
		if opened := r.StorageBreaker.Report(); opened {
			logger.Info("treating context storage as unavailable across the install; "+
				"holding work rather than failing it", "conversation", conv.Name)
		}
	}

	return state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		c.RuntimePod = ""
		// Inflight is NOT cleared here. A pod that never started ran nothing, so
		// there is no work to re-dispatch and nothing to reconcile away; the input
		// is still pending and will be dispatched to the replacement pod.
		c.RuntimeStartFailures++
		now := time.Now().UTC()
		c.LastRuntimeStartFailure = &now
		c.SetCondition(state.Condition{
			Type:    ConditionRuntimeStarted,
			Status:  state.ConditionFalse,
			Reason:  fail.Reason,
			Message: fail.Message,
		})
	})
}

// clearRuntimeStartFailure records that a runtime pod finally started, resetting
// the backoff. Writes only on an actual change, so a healthy conversation does
// not spend a status patch per reconcile.
func (r *ConversationReconciler) clearRuntimeStartFailure(ctx context.Context, conv *state.ConversationRecord) error {
	existing := conv.FindCondition(ConditionRuntimeStarted)
	if conv.RuntimeStartFailures == 0 && conv.LastRuntimeStartFailure == nil &&
		existing != nil && existing.Status == state.ConditionTrue {
		return nil
	}
	return state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		c.RuntimeStartFailures = 0
		c.LastRuntimeStartFailure = nil
		// Only conversations that have actually failed to start carry this
		// condition. A conversation whose pods have always come up stays
		// condition-free rather than accumulating a permanent "everything is fine".
		if c.FindCondition(ConditionRuntimeStarted) != nil {
			c.SetCondition(state.Condition{
				Type:    ConditionRuntimeStarted,
				Status:  state.ConditionTrue,
				Reason:  runtimescontract.ReasonStarted,
				Message: "runtime pod is running",
			})
		}
	})
}

// createRuntimePod re-checks the conversation cap against a FRESH pod list —
// admission decided against a possibly stale cache, so this is the last word —
// and evicts an idle worker when that is what a slot costs. Returns
// created=false when every slot is held by a busy conversation.
func (r *ConversationReconciler) createRuntimePod(ctx context.Context, conv *state.ConversationRecord) (bool, error) { //nolint:cyclop,funlen,gocognit // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	logger := log.FromContext(ctx)

	ok, release, err := r.reserveSlot(ctx, conv)
	if !ok {
		return false, err
	}
	created := false
	defer func() {
		if !created {
			release()
		}
	}()

	var profile agentopsv1alpha1.AgentProfile
	if getErr := r.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: conv.ProfileRef}, &profile); getErr != nil {
		return false, getErr //nolint:wrapcheck // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	}
	mcpRes, mcpCM, err := r.ensureMCPConfigMap(ctx, conv)
	if err != nil {
		// A binding that cannot resolve stays visible on the conversation and
		// the pod is not created with silently reduced capability.
		reason := "MCPResolutionFailed"
		if mcpRes.Conflict == runtimescontract.ConflictRawNotExclusive {
			reason = "RawConfigNotExclusive"
		}
		r.setToolingCondition(ctx, conv, state.ConditionFalse, reason, err.Error())
		return false, err
	}
	r.setToolingCondition(ctx, conv, state.ConditionTrue, "Resolved", "")

	// resolve the execution backend from the conversation's OWN snapshot:
	// conv.runtimeRef -> profile.runtimeRef (deprecated) -> "default" CR ->
	// bootstrap, with conv.serviceAccountName overriding the runtime's identity.
	// The Pipeline is deliberately absent — its choice was resolved into these
	// fields at creation, so editing it cannot re-wire this pod.
	backend, err := r.peers().Backend(ctx, conv.ID)
	if err != nil {
		return false, err
	}

	// Named from the CRs alone, no Secret or ConfigMap read (decision 5 of
	// split-conversation-namespace): what the pod about to be built will ask
	// the kubelet to resolve, in the conversations namespace.
	r.setExpectedReferencesCondition(ctx, conv, &profile, mcpRes, backend)

	// A KNOWN-BAD volume costs CONTINUITY, not availability.
	//
	// Once the same conversation has failed to start repeatedly for a
	// storage-attributable reason, waiting longer buys nothing: the volume is
	// not coming back on its own, and every further attempt reproduces the same
	// unattachable mount. Starting WITHOUT the volume lets the agent answer —
	// and the conversation says it lost its memory, because a run that silently
	// answered fresh is the degradation the continuity rules forbid.
	//
	// Deliberately NOT triggered by the install-wide breaker: that one HOLDS
	// work, which is right while an outage may still be transient. This is the
	// end of that road, for one conversation that has exhausted its retries.
	degraded := r.contextLost(conv)
	if degraded {
		logger.Info("starting a runtime pod WITHOUT its context volume; the conversation has lost its memory",
			"conversation", conv.Name, "failures", conv.RuntimeStartFailures)
	}

	built, err := r.peers().BuildPod(ctx, runtimescontract.BuildPod{ConversationID: conv.ID, MCPConfigMap: mcpCM, ContextLost: degraded})
	if err != nil {
		return false, err
	}
	pod := &corev1.Pod{}
	if err := json.Unmarshal(built.Manifest, pod); err != nil {
		return false, fmt.Errorf("decode the runtime pod of %s: %w", conv.Name, err)
	}
	pod.Namespace = r.Namespaces.Conversations
	if err := r.own(conv, pod); err != nil {
		return false, err
	}
	if err := r.Create(ctx, pod); err != nil {
		if apierrors.IsAlreadyExists(err) {
			created = true
			release()
			return true, nil
		}
		return false, err //nolint:wrapcheck // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	}
	created = true
	r.awaitVisible(ctx, conv.ID, release)
	r.emitRuntimeStarting(conv, pod.Name, degraded)
	return true, r.recordRuntimePod(ctx, conv, pod.Name, built.Mediation, degraded)
}

// emitRuntimeStarting records the pod's creation: everything from here until
// the agent's first /work is scheduling and boot, and used to be a silent gap
// in the sequence.
func (r *ConversationReconciler) emitRuntimeStarting(conv *state.ConversationRecord, podName string, degraded bool) {
	r.Activity.Emit(activity.Event{
		Kind:         activity.KindRuntimeStarting,
		Status:       activity.StatusOK,
		Conversation: conv.Name,
		From:         &activity.NodeRef{Kind: activity.NodeConversation, Name: conv.Name},
		To:           &activity.NodeRef{Kind: activity.NodeRuntime, Name: podName},
		Detail:       "runtime pod created" + degradedSuffix(degraded),
	})
}

// runtimeWaitReasons are the start-failure reasons worth surfacing before a
// pod is reaped (activity-telemetry design D2). ReasonNotStarted — the
// generic "still booting, within deadline" catch-all ClassifyStuckPod falls
// back to — is deliberately absent: emitting it would relabel today's
// ordinary wait as an anomaly.
var runtimeWaitReasons = map[string]bool{ //nolint:gochecknoglobals // the closed reason vocabulary ClassifyStuckPod emits, named once so this check and that classifier cannot drift
	runtimescontract.ReasonUnschedulable:       true,
	runtimescontract.ReasonImageUnavailable:    true,
	runtimescontract.ReasonInitContainerFailed: true,
	runtimescontract.ReasonVolumeUnavailable:   true,
}

// emitRuntimeWaiting surfaces a stuck pod's specific start reason the moment
// the reconciler observes it, rather than waiting for the pod to be reaped
// (activity-telemetry design D1) — deduplicated per pod by runtimeWaitSeen,
// so the SAME reason observed again does nothing and only a CHANGED reason
// emits again.
func (r *ConversationReconciler) emitRuntimeWaiting(conv *state.ConversationRecord, podName string, fail runtimescontract.StartFailure) {
	if !runtimeWaitReasons[fail.Reason] {
		return
	}
	if prev, loaded := r.runtimeWaitSeen.Swap(podName, fail.Reason); loaded && prev == fail.Reason {
		return
	}
	r.Activity.Emit(activity.Event{
		Kind:         activity.KindRuntimeWaiting,
		Status:       activity.StatusOK,
		Conversation: conv.Name,
		From:         &activity.NodeRef{Kind: activity.NodeConversation, Name: conv.Name},
		To:           &activity.NodeRef{Kind: activity.NodeRuntime, Name: podName},
		Detail:       fail.Reason + ": " + fail.Message,
	})
}

// forgetRuntimeWait clears the dedup entry recorded for podName, once the
// pod either starts or is reaped — a replacement pod reports its own reasons
// fresh, never suppressed by a predecessor's history.
func (r *ConversationReconciler) forgetRuntimeWait(podName string) {
	r.runtimeWaitSeen.Delete(podName)
}

// recordRuntimePod writes the created pod onto the conversation.
func (r *ConversationReconciler) recordRuntimePod(ctx context.Context, conv *state.ConversationRecord, podName string, mediation *runtimescontract.Mediation, degraded bool) error { //nolint:revive // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	return state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		c.RuntimePod = podName
		// What mediation actually covers, judged from the endpoints just compiled.
		// A conversation with one unenforceable endpoint is not mostly mediated, and
		// an operator who enabled the feature has every reason to think otherwise
		// unless told.
		applyMediation(c, mediation)
		if degraded {
			// The handle names a context this pod cannot reach. Clearing it is what
			// stops the next run failing a continuation that can never succeed —
			// and the condition is what stops the loss being silent.
			c.RuntimeContextID = ""
			c.SessionID = ""
			c.SetCondition(state.Condition{
				Type:   ConditionContextContinuity,
				Status: state.ConditionFalse,
				Reason: "ContextVolumeUnusable",
				Message: "the context volume could not be attached after repeated attempts; " +
					"this conversation is running without its previous memory",
			})
		}
	})
}

// degradedStartAfter is how many consecutive storage-attributable start
// failures mean the volume is not coming back for this conversation.
//
// Generous, because the alternative to waiting is losing memory: a transient
// attach problem must be given every chance the backoff already provides. By
// the fifth failure the backoff has spread the attempts over many minutes, and
// the same mount has failed every time.
const degradedStartAfter = 5

// contextLost reports whether this conversation should start without its
// context volume.
func (r *ConversationReconciler) contextLost(conv *state.ConversationRecord) bool {
	if conv.RuntimeStartFailures < degradedStartAfter {
		return false
	}
	// Only when the recorded reason was about STORAGE. A conversation whose
	// pods could not be scheduled must never be stripped of its context — it
	// would lose its memory for a capacity problem.
	cond := conv.FindCondition(ConditionRuntimeStarted)
	return cond != nil && cond.Reason == runtimescontract.ReasonVolumeUnavailable
}

// ensureMCPConfigMap renders the conversation's MCP from the configs its wiring
// bound, into a conversation-OWNED agentops-mcp-conv-<conversation> that GCs
// with it. There is no profile branch and no shared profile-keyed ConfigMap:
// capabilities come only from the Pipeline, so two pipelines binding different
// configs to one profile cannot collide by construction.
//
// A conversation with no binding compiles to an empty document — no servers,
// which is what an unwired conversation should get.
func (r *ConversationReconciler) ensureMCPConfigMap(ctx context.Context,
	conv *state.ConversationRecord) (runtimescontract.CompiledMCP, string, error) {

	var refs []string
	if conv.MCPConfigs != nil {
		refs = conv.MCPConfigs.Refs
	}
	res, err := r.peers().CompileBound(ctx, refs)
	if err != nil {
		return runtimescontract.CompiledMCP{}, "", errors.New(Detail(err))
	}
	if res.Conflict != "" {
		return res, "", errors.New(res.Message)
	}
	if res.JSON == "" { // raw ref is mounted directly
		return res, "", nil
	}
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name: domain.MCPConfigMapName(conv.Name), Namespace: r.Namespaces.Conversations,
	}}
	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, cm, func() error {
		cm.Data = map[string]string{"mcp.json": res.JSON}
		return r.own(conv, cm)
	})
	return res, cm.Name, err //nolint:wrapcheck // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
}

// applyMediation sets or clears the EgressMediated condition from what the pod
// build reported egress mediation covers. A conversation that is not mediated
// carries no claim, and an install that never enabled the feature must not
// accumulate a permanent condition about it.
func applyMediation(c *state.ConversationRecord, m *runtimescontract.Mediation) {
	if m == nil {
		c.RemoveCondition(runtimescontract.ConditionEgressMediated)
		return
	}
	status := state.ConditionFalse
	if m.Enforced {
		status = state.ConditionTrue
	}
	c.SetCondition(state.Condition{
		Type: runtimescontract.ConditionEgressMediated, Status: status, Reason: m.Reason, Message: m.Message,
	})
}

// setToolingCondition surfaces binding resolution on the conversation.
// Conversations without bindings carry no such condition.
func (r *ConversationReconciler) setToolingCondition(ctx context.Context, conv *state.ConversationRecord,
	status, reason, message string) {

	if conv.MCPConfigs == nil && conv.Toolsets == nil {
		return
	}
	err := state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		c.SetCondition(state.Condition{Type: ConditionToolingResolved, Status: status, Reason: reason, Message: message})
	})
	if err != nil {
		log.FromContext(ctx).Error(err, "patching ToolingResolved condition", "conversation", conv.Name)
	}
}
