// Package controller reconciles Conversations: chat topic, MCP ConfigMap,
// runtime pod lifecycle (cap + idle eviction), input pruning.
package handler

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/domain"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/domain/storagebreaker"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// ConditionContextContinuity reports whether this conversation still carries the
// context it accumulated. False means a run could not reach it and the thread
// restarted — the one failure that otherwise leaves a conversation looking
// entirely healthy while answering without memory.
//
// The MESSAGE is whatever the runtime reported, verbatim: the manager does not
// know where a given runtime keeps context, so it does not diagnose.
const ConditionContextContinuity = "ContextContinuity"

// ConditionToolingResolved reports whether a conversation's wiring-level
// tooling bindings (mcpConfigs / toolsets) could be resolved. Only set on
// conversations that carry a binding — binding-less conversations have nothing
// to resolve and stay condition-free.
const ConditionToolingResolved = "ToolingResolved"

// ConditionDeliveryPending reports that a run's answer is recorded on the
// conversation but has not reached every bound thread.
//
// It exists because the failure it names was INVISIBLE: on 2026-08-13 rejected
// sends left 22 threads empty for four and a half hours while the answers sat
// in status.runs[].result and the operator reported itself healthy. The reply
// was already derivable; nothing said it was owed.
//
// Derived on every reconcile from the same walk that re-enqueues, so it adds no
// second source of truth — it is a reading of runs[].delivered[], not a record.
const ConditionDeliveryPending = "DeliveryPending"

// ConditionRuntimeStarted reports whether this conversation's runtime pod
// reached a running state, and when it did not, WHY — in the kubelet's own
// words rather than ours.
//
// It exists because the failure it names was silent. On 2026-08-20 five pods
// sat in ContainerCreating for fifteen hours behind a corrupt filesystem,
// holding every capacity slot, and the only condition on any of them read
// DeliveryPending=False / AllDelivered — which looks like health. Nothing said
// a pod could not start, so nothing said the install was down.
//
// Set only on conversations that have actually failed to start one: a
// conversation whose pods have always come up carries no condition rather than
// a standing declaration of fine.
const ConditionRuntimeStarted = "RuntimeStarted"

// MCPConfigMapName returns the ConfigMap holding a conversation's compiled
// mcp.json. Always conversation-keyed: capabilities come from the wiring, so
// there is no shared profile-owned document to collide over.
func MCPConfigMapName(conv string) string { return domain.MCPConfigMapName(conv) }

// ConversationReconciler reconciles Conversation objects.
type ConversationReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// Conversations, Runs and Blobs are the only way the reconciler reaches a
	// Conversation, its run history or a queued input's payload (state-store
	// design D-2).
	Conversations state.Collection[state.ConversationRecord]
	Runs          state.Appended[state.ConversationRecord, state.Run]
	Blobs         state.Blobs
	// Inputs is the conversations' input queue: its waiting inputs are work
	// for a pod, a held input is put back on it when its pod is gone, and a
	// deleted conversation's are purged from it. Nil is the legacy-only
	// reconciler, which sees the record's own inputs and nothing else.
	Inputs *inputqueue.Queue
	// Namespaces is the control/conversations pair (split-conversation-
	// namespace). The runtime pod, its MCP ConfigMap, `liveRuntimePods` and
	// the synthetic owner reference to this Conversation (kube backend) all
	// name Namespaces.Conversations — a pod cannot run as an account or mount
	// a claim across a namespace, so the owner and its dependents share one.
	// Every wiring read (Pipeline, AgentProfile, AgentRuntime, Channel,
	// toolsets, MCP configs) names Namespaces.Control.
	Namespaces kernel.Namespaces
	// NoOwnerReference stops the reconciler putting an owner reference on the
	// runtime pod and the MCP ConfigMap. Set it when conversations are NOT
	// Kubernetes objects (the nats backend): the garbage collector reads an
	// owner reference as a claim that a live object of that kind, name and UID
	// exists, finds none, and deletes the dependent at once — the pod is
	// created and collected in a loop. The zero value keeps the reference,
	// which is right wherever a Conversation object stands behind the record.
	// An OrphanSweeper stands in for the collector when this is set.
	NoOwnerReference bool
	// MaxActiveConversations caps simultaneously ACTIVE conversations — a
	// conversation is active while a runtime pod exists for it. Counted from
	// live pods, never from status: a pod stuck Pending on an unschedulable
	// node, or a status patch lost to a conflict, must not inflate capacity.
	//
	// This is the CONVERSATIONS pool only (separate-member-slot-pool design
	// D-1/D-2): an uncaused conversation, CausedBy unset. A Coordinator
	// member draws from MaxActiveMembers instead, a fully independent
	// ceiling — admission, FIFO, idle eviction and the freed-slot wake-up are
	// all scoped to one pool, through poolOf/splitPools, never a shared
	// count.
	MaxActiveConversations int
	// MaxActiveMembers caps simultaneously ACTIVE Coordinator members — a
	// conversation an `invoke` created, CausedBy set. Same counting rule as
	// MaxActiveConversations, over the other pool.
	MaxActiveMembers int
	// Ops carries outbound channel operations (topic creation) to the serving
	// channel implementation; nil disables chat entirely (tests).
	Ops *Outbox
	// CloseTopicGrace overrides how long deletion waits on close-topic ops;
	// zero means DefaultCloseTopicGrace.
	CloseTopicGrace time.Duration
	// RuntimeStartDeadline bounds how long a runtime pod may sit without
	// reaching Running before it is reaped; zero means
	// domain.DefaultRuntimeStartDeadline. A pod that never starts still COUNTS against
	// the cap for as long as it exists — this bounds how long that is, which is
	// a different thing from exempting it.
	RuntimeStartDeadline time.Duration
	// MasterToken derives AOPS_MCP_TOKEN for a Coordinator-rooted conversation
	// whose wiring binds the aops MCPConfig (design D-F) — the same
	// ADAPTER_TOKEN every other derived token in this manager is HMAC'd from.
	// Empty disables the injection (tests), same as every other optional field
	// here.
	MasterToken string
	// StorageBreaker is the install-wide judgement about whether context
	// storage is reachable. SHARED with the HTTP API, which feeds it the
	// reporting edge; the reconciler feeds it the PROVISIONING edge — a pod
	// that cannot attach its volume is the same incident as a run that cannot
	// reach its context. Nil disables the provisioning edge entirely (tests).
	StorageBreaker *storagebreaker.Breaker

	// Concurrency is how many conversations reconcile at once. Zero means
	// DefaultConversationConcurrency.
	Concurrency int

	slots slots

	// ChatBudget bounds every chat-channel step of one reconcile together
	// (topics, thread fan-out, member results). Zero means
	// DefaultConversationChatBudget.
	ChatBudget time.Duration

	// ReconcileTimeout bounds one reconcile. Zero means
	// DefaultConversationReconcileTimeout.
	ReconcileTimeout time.Duration
	// Activity records the hops the reconciler mediates — currently the runtime
	// pod being created, which is otherwise the largest invisible gap in a
	// conversation's timeline. Nil is usable and ignores every emission.
	Activity *activity.Log
	// runtimeWaitSeen is the last specific start-blocker reason (string)
	// reported for each pod (keyed by pod name), so a reason already surfaced
	// does not re-emit every reconcile. In-memory, best-effort and LOSSY,
	// consistent with the activity ring's own declared-lossy contract
	// (activity-telemetry design D3) — a manager restart may re-announce one
	// reason once, which costs a redundant line, never a missed one.
	runtimeWaitSeen sync.Map
	// Peers reaches the channels, runtimes and wiring modules over their
	// contracts.
	Peers Peers
	// Recorder emits Kubernetes events on the Conversation. Nil disables them
	// (tests), because an event is a report and never a control path.
	Recorder record.EventRecorder
	// Router closes conversations. The reconciler depends on it so the TIMER
	// closes through the same path /close does — a farewell on every bound
	// thread, and one implementation of the close. The alternative is a second
	// farewell, which is exactly what the one-implementation rule forbids.
	// Nil disables autoclose.
	Router *Router
	// AUTOCLOSE: a finished conversation is closed once it has been INACTIVE
	// this long. Measured from last activity, never from creation — a
	// conversation created last week that answered an hour ago is busy, not old.
	AutoCloseEnabled bool
	AutoCloseIdleAge time.Duration
	// AUTODELETE: a CLOSED conversation is deleted this long after ClosedAt.
	// A separate flag rather than "delete when both are set": autoclose with
	// autodelete off — a lane that tidies itself and keeps its record — is the
	// common configuration, and must not require declining the destructive half.
	AutoDeleteEnabled   bool
	AutoDeleteClosedAge time.Duration
	// ReplicaIdentity named THIS process for the status.threads[].claim this
	// reconciler used to write (durable-chat-ops-broker). async-command-bus
	// design D-11 retires that claim — EnqueueEnsureTopic's own bus-level
	// CommandID dedup replaces it — so this field is no longer read by any
	// decision here. Left wired rather than removed: main.go derives it from
	// os.Hostname() for httpapi.Server.ReplicaIdentity too (the still-live
	// leader-proxy identity, a DIFFERENT field on a different struct despite
	// the shared name), so dropping it here would save nothing. Section 8/12
	// decide whether a chart-facing trace of it should be deprecated.
	ReplicaIdentity string
	// ClaimStaleness bounded how long an ensure-topic claim may sit with no
	// thread yet before being treated as abandoned. Retired along with the
	// claim it bounded (async-command-bus design D-11): nothing reads this
	// field any more. Left wired, not removed — the chart's own
	// claimStalenessSeconds value still feeds it via CLAIM_STALENESS_SECONDS
	// (main.go), and D-11's own text ("the lease defaults to five minutes
	// through the existing claimStalenessSeconds") was investigated and found
	// to describe channelshandler.ReclaimAfter/the bus's own hardcoded 5-minute
	// LeaseDuration (commandbus/memory, commandbus/nats — deliberately kept
	// equal to ReclaimAfter, not sourced from this chart value, whose own
	// default of 90s does not even match "five minutes"), not an instruction
	// to repurpose this field into that lease's configuration. No Go wiring
	// change follows from it; section 8/12 decide whether the now-inert
	// chart value should be deprecated or kept.
	ClaimStaleness time.Duration
	// Commands is the shared processor Reconcile sends its command on, and the
	// one the idle timer's auto-close posts its "conv" commands to
	// (async-command-bus task 5.4: instead of calling
	// Router.AutoCloseConversation inline). main plugs it, calls
	// RegisterCommands and registers the conversation commands on it; nil (a
	// test) reconciles directly and closes inline.
	Commands *command.Processor
}

// DefaultClaimStalenessSeconds was the fallback claim staleness bound when
// the chart's claimStalenessSeconds value was unset. Retired with
// ClaimStaleness (async-command-bus design D-11, see that field's own
// comment) — kept defined only because it is still the value the field's
// doc comment and any pre-upgrade chart render refer to.
const DefaultClaimStalenessSeconds = 90

// Reconcile runs one reconcile pass for the named conversation under the
// reconcile timeout. The controller-runtime trigger reaches it through the
// registered contract.ReconcileConversation command; a caller without a
// processor (a test) calls it directly.
func (r *ConversationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	timeout := r.ReconcileTimeout
	if timeout <= 0 {
		timeout = DefaultConversationReconcileTimeout
	}
	// A call that never answers must become an error the queue retries, never
	// a worker held for good.
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return r.reconcile(ctx, req)
}

// RegisterCommands registers the reconcile handler on the shared processor.
func (r *ConversationReconciler) RegisterCommands() {
	_ = command.Register(r.Commands, func(c contract.ReconcileConversation) (contract.ReconcileResult, error) {
		res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: c.Name, Namespace: c.Namespace}})
		return contract.ReconcileResult{Requeue: res.Requeue, RequeueAfter: res.RequeueAfter}, err
	})
}

// Requeue intervals the reconcile pass chooses between, named so the
// orchestration reads as decisions rather than durations.
const (
	pendingRequeue      = 30 * time.Second // waiting on capacity or storage
	topicPendingRequeue = 15 * time.Second // a chat topic's binding still owed
	workerRequeue       = 60 * time.Second // a worker is wanted: revisit
)

func (r *ConversationReconciler) reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	key := state.Key(req.Name)
	conv, _, runs, err := r.Runs.GetWithItems(ctx, key)
	if err != nil {
		return ctrl.Result{}, state.IgnoreNotFound(err)
	}

	if result, done, lifecycleErr := r.settleLifecycle(ctx, &conv); done {
		return result, lifecycleErr
	}

	deadlineRequeue, err := r.enforceBudgetDeadline(ctx, &conv)
	if err != nil {
		return ctrl.Result{}, err
	}

	queued := inputqueue.Queued(ctx, r.Inputs, conv.Name)
	pass := passState{needsWorker: inputqueue.NeedsWorker(&conv, queued)}

	pass.podExists, err = r.settleRuntimePod(ctx, &conv)
	if err != nil {
		return ctrl.Result{}, err
	}

	if result, done, admitErr := r.admitWorker(ctx, &conv, pass); done {
		return result, admitErr
	}

	pass.topicPending = r.deliverThread(ctx, &conv, runs)

	if result, done, createErr := r.provisionRuntimePod(ctx, &conv, pass); done {
		return result, createErr
	}

	if phaseErr := r.setPhase(ctx, &conv, conversationPhase(&conv, queued)); phaseErr != nil {
		return ctrl.Result{}, phaseErr
	}

	result, err := r.nextPass(ctx, &conv, runs, pass)
	return capRequeue(result, deadlineRequeue), err
}

// passState is what a pass knows about the conversation's runtime pod and
// thread: whether the conversation wants a pod, whether one exists and whether
// a chat topic binding is still owed.
type passState struct{ needsWorker, podExists, topicPending bool }

// lacksPod reports a conversation wanting a pod it does not have.
func (d passState) lacksPod() bool { return d.needsWorker && !d.podExists }

// provisionRuntimePod creates the pod a conversation wants and lacks. done
// reports the pass ends here with result and err.
func (r *ConversationReconciler) provisionRuntimePod(ctx context.Context, conv *state.ConversationRecord, pass passState) (ctrl.Result, bool, error) {
	if !pass.lacksPod() {
		return ctrl.Result{}, false, nil
	}
	created, err := r.createRuntimePod(ctx, conv)
	if err != nil {
		return ctrl.Result{}, true, err
	}
	if !created { // cap re-checked against a fresh list and lost the race
		return ctrl.Result{RequeueAfter: pendingRequeue}, true, r.enterPending(ctx, conv)
	}
	return ctrl.Result{}, false, nil
}

// nextPass chooses how the pass ends: a requeue while a topic binding is owed
// or a worker is wanted, otherwise the auto-close decision.
func (r *ConversationReconciler) nextPass(ctx context.Context, conv *state.ConversationRecord, runs []state.Run, pass passState) (ctrl.Result, error) {
	if pass.topicPending {
		return ctrl.Result{RequeueAfter: topicPendingRequeue}, nil
	}
	if pass.needsWorker {
		return ctrl.Result{RequeueAfter: workerRequeue}, nil
	}
	return r.autoClose(ctx, conv, runs, pass.podExists)
}

// conversationPhase is the phase bookkeeping: working with an inflight unit,
// queued with pending inputs, idle otherwise.
func conversationPhase(conv *state.ConversationRecord, pendingInputs int) string {
	if conv.Inflight != nil {
		return state.PhaseWorking
	}
	if pendingInputs > 0 {
		return state.PhaseQueued
	}
	return state.PhaseIdle
}

// settleLifecycle handles a conversation on its way out, the close finalizer,
// a closed conversation and an orphaned member. done reports the pass ends
// here with result and err.
func (r *ConversationReconciler) settleLifecycle(ctx context.Context, conv *state.ConversationRecord) (result ctrl.Result, done bool, err error) {
	// A conversation on its way out archives its threads first — by /close or by
	// `kubectl delete conversation`, both take this path.
	if conv.DeletionRequestedAt != nil {
		result, err = r.finalizeClose(ctx, conv)
		return result, true, err
	}
	if !slices.Contains(conv.Finalizers, FinalizerCloseTopics) {
		if patchErr := state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
			c.Finalizers = append(c.Finalizers, FinalizerCloseTopics)
		}); patchErr != nil {
			return ctrl.Result{}, true, state.IgnoreNotFound(patchErr)
		}
	}

	// CLOSED IS INERT. Everything after this provisions something — a
	// topic, a ConfigMap, a pod, a work unit — and a closed conversation gets
	// none of it. A closed conversation is not a place work can land, so
	// there is nothing to prune toward either.
	if conv.Phase == state.PhaseClosed {
		result, err = r.reconcileClosed(ctx, conv)
		return result, true, err
	}
	return r.closeOrphanedMember(ctx, conv)
}

// closeOrphanedMember closes a member whose parent record is gone.
//
// A MEMBER NEVER OUTLIVES ITS PARENT. A member whose parent record is
// gone (rolled back by a storage disturbance, or removed by a path that
// missed it) has no root to report to and nothing to be reached from, so
// it is closed here and left to the auto-delete clock. Only a definite
// not-found counts: a failed read says nothing about the parent.
func (r *ConversationReconciler) closeOrphanedMember(ctx context.Context, conv *state.ConversationRecord) (ctrl.Result, bool, error) {
	if conv.CausedBy == nil || r.Router == nil {
		return ctrl.Result{}, false, nil
	}
	// By ID, not by Get-by-name: CausedBy.Parent names the parent's ID, so a
	// new conversation created under the parent's old Name is never mistaken
	// for it still existing (conversation-identity, Decision 6).
	parents, err := r.Conversations.List(ctx, state.ByID, conv.CausedBy.Parent)
	if err != nil || len(parents) != 0 {
		return ctrl.Result{}, false, nil
	}
	log.FromContext(ctx).Info("closing an orphaned member: its parent conversation no longer exists",
		"conversation", conv.Name, "parentId", conv.CausedBy.Parent)
	return ctrl.Result{}, true, r.Router.CloseConversationReason(ctx, conv, "its parent conversation no longer exists")
}

// enforceBudgetDeadline is the DEADLINE budget edge: a Coordinator-rooted
// conversation past its own snapshotted deadline ESCALATES to a person, once
// per budget window, and is never closed, and neither are its members. The
// deadline only applies until the root has escalated: after that it waits on a
// person, and the next root input opens a fresh window. The pass then carries
// on to dispatch, so an expired budget never blocks queued inputs.
//
// A deadline still ahead does NOT return early: the returned duration only
// CAPS whichever requeue the pass would otherwise choose, so the reconciler is
// guaranteed to revisit no later than the deadline itself.
func (r *ConversationReconciler) enforceBudgetDeadline(ctx context.Context, conv *state.ConversationRecord) (time.Duration, error) {
	budget := conv.Budget
	if budget == nil || budget.Deadline == nil || r.Router == nil || conv.EscalatedThisWindow() {
		return 0, nil
	}
	if budget.Deadline.After(time.Now()) {
		return time.Until(*budget.Deadline), nil
	}
	digest := fmt.Sprintf("budget-exceeded: deadline (%s) passed", budget.Deadline.Format(time.RFC3339))
	return 0, r.escalateBudgetExceeded(ctx, conv, digest)
}

// DefaultConversationConcurrency is the default number of conversations
// reconciled at once. The workqueue never runs one conversation on two
// workers, so what is shared between conversations is guarded explicitly
// (slotMu), not by there being one worker.
const DefaultConversationConcurrency = 4

// DefaultConversationReconcileTimeout bounds a single reconcile.
const DefaultConversationReconcileTimeout = 2 * time.Minute

// DefaultConversationChatBudget is how long one reconcile may spend on chat
// delivery before it moves on to starting the agent.
const DefaultConversationChatBudget = 10 * time.Second

func (r *ConversationReconciler) chatBudget() time.Duration {
	if r.ChatBudget > 0 {
		return r.ChatBudget
	}
	return DefaultConversationChatBudget
}

// ConcurrencyOrDefault is how many conversations reconcile at once.
func (r *ConversationReconciler) ConcurrencyOrDefault() int {
	if r.Concurrency > 0 {
		return r.Concurrency
	}
	return DefaultConversationConcurrency
}

// peers is how the reconciler reaches the modules around it.
func (r *ConversationReconciler) peers() Peers { return r.Peers }

// eventRef names a conversation for a Kubernetes event. An event is a report
// and never a control path, so a reference is all it needs — the record is not
// a Kubernetes object under every backend.
func (r *ConversationReconciler) eventRef(conv *state.ConversationRecord) *corev1.ObjectReference {
	return &corev1.ObjectReference{
		APIVersion: agentopsv1alpha1.GroupVersion.String(), Kind: conversationKind,
		Namespace: r.Namespaces.Conversations, Name: conv.Name, UID: types.UID(conv.ID),
	}
}

// conversationKind is the kind an owner reference or event reference names.
const conversationKind = "Conversation"

// ownerOf is the owner a runtime pod or ConfigMap carries a controller
// reference to. Built from the record's identity alone (design D-7): the
// owner link is the second net under explicit release, and it only needs the
// kind, name and UID, not a Kubernetes object to read them from.
func (r *ConversationReconciler) ownerOf(conv *state.ConversationRecord) *metav1.PartialObjectMetadata {
	return &metav1.PartialObjectMetadata{
		TypeMeta: metav1.TypeMeta{APIVersion: agentopsv1alpha1.GroupVersion.String(), Kind: conversationKind},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: r.Namespaces.Conversations, Name: conv.Name, UID: types.UID(conv.ID),
		},
	}
}

// own makes the conversation the controller of obj — the second net under
// explicit release — unless NoOwnerReference says no Kubernetes object stands
// behind the record, in which case a reference could only point at nothing.
func (r *ConversationReconciler) own(conv *state.ConversationRecord, obj client.Object) error {
	if r.NoOwnerReference {
		return nil
	}
	return controllerutil.SetControllerReference(r.ownerOf(conv), obj, r.Scheme) //nolint:wrapcheck // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
}
