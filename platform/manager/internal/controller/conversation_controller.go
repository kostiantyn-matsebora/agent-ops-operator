// Package controller reconciles Conversations: chat topic, MCP ConfigMap,
// runtime pod lifecycle (cap + idle eviction), input pruning.
package controller

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convtask"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/dispatch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/mcpcompile"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namespace"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/storagebreaker"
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
func MCPConfigMapName(conv string) string { return convMCPConfigMapName(conv) }

func convMCPConfigMapName(conv string) string { return "agentops-mcp-conv-" + conv }

// ConversationReconciler reconciles Conversation objects.
type ConversationReconciler struct {
	client.Client
	Scheme  *runtime.Scheme
	Runtime runtimepod.Config
	// Conversations, Runs and Blobs are the only way the reconciler reaches a
	// Conversation, its run history or a queued input's payload (state-store
	// design D-2).
	Conversations state.Collection[state.ConversationRecord]
	Runs          state.Appended[state.ConversationRecord, state.Run]
	Blobs         state.Blobs
	// Namespaces is the control/conversations pair (split-conversation-
	// namespace). The runtime pod, its MCP ConfigMap, `liveRuntimePods` and
	// the synthetic owner reference to this Conversation (kube backend) all
	// name Namespaces.Conversations — a pod cannot run as an account or mount
	// a claim across a namespace, so the owner and its dependents share one.
	// Every wiring read (Pipeline, AgentProfile, AgentRuntime, Channel,
	// toolsets, MCP configs) names Namespaces.Control.
	Namespaces namespace.Namespaces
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
	Ops *chat.OpQueue
	// CloseTopicGrace overrides how long deletion waits on close-topic ops;
	// zero means DefaultCloseTopicGrace.
	CloseTopicGrace time.Duration
	// RuntimeStartDeadline bounds how long a runtime pod may sit without
	// reaching Running before it is reaped; zero means
	// DefaultRuntimeStartDeadline. A pod that never starts still COUNTS against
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
	// DrainAware releases idle runtime pods from a node that is going down, so
	// a shared context volume detaches before the machine reboots. OFF by
	// default and gated in the chart: nodes are cluster-scoped, and reading
	// them is this manager's only cluster-scoped permission.
	DrainAware bool
	// Activity records the hops the reconciler mediates — currently the runtime
	// pod being created, which is otherwise the largest invisible gap in a
	// conversation's timeline. Nil is usable and ignores every emission.
	Activity *activity.Log
	// Recorder emits Kubernetes events on the Conversation. Nil disables them
	// (tests), because an event is a report and never a control path.
	Recorder record.EventRecorder
	// Router closes conversations. The reconciler depends on it so the TIMER
	// closes through the same path /close does — a farewell on every bound
	// thread, and one implementation of the close. The alternative is a second
	// farewell, which is exactly what the one-implementation rule forbids.
	// Nil disables autoclose.
	Router *chat.Router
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
	// to describe chat.ReclaimAfter/the bus's own hardcoded 5-minute
	// LeaseDuration (commandbus/memory, commandbus/nats — deliberately kept
	// equal to ReclaimAfter, not sourced from this chart value, whose own
	// default of 90s does not even match "five minutes"), not an instruction
	// to repurpose this field into that lease's configuration. No Go wiring
	// change follows from it; section 8/12 decide whether the now-inert
	// chart value should be deprecated or kept.
	ClaimStaleness time.Duration
	// Bus is the command bus (async-command-bus task 5.4): when set, the
	// idle timer's auto-close and the deadline budget edge ENQUEUE a "conv"
	// task instead of calling Router.AutoCloseConversation/
	// CloseBudgetExceeded inline. Nil (tests, a reconciler built without
	// one) keeps today's exact inline behaviour — this field only adds a
	// path, it never removes the old one.
	Bus commandbus.Bus
}

// DefaultClaimStalenessSeconds was the fallback claim staleness bound when
// the chart's claimStalenessSeconds value was unset. Retired with
// ClaimStaleness (async-command-bus design D-11, see that field's own
// comment) — kept defined only because it is still the value the field's
// doc comment and any pre-upgrade chart render refer to.
const DefaultClaimStalenessSeconds = 90

// Reconcile implements the reconciliation loop.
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

func (r *ConversationReconciler) reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	key := state.Key(req.Name)
	conv, _, runs, err := r.Runs.GetWithItems(ctx, key)
	if err != nil {
		return ctrl.Result{}, state.IgnoreNotFound(err)
	}

	// A conversation on its way out archives its threads first — by /close or by
	// `kubectl delete conversation`, both take this path.
	if conv.DeletionRequestedAt != nil {
		return r.finalizeClose(ctx, &conv)
	}
	if !slices.Contains(conv.Finalizers, FinalizerCloseTopics) {
		if err := state.Patch(ctx, r.Conversations, &conv, func(c *state.ConversationRecord) {
			c.Finalizers = append(c.Finalizers, FinalizerCloseTopics)
		}); err != nil {
			return ctrl.Result{}, state.IgnoreNotFound(err)
		}
	}

	// CLOSED IS INERT. Everything below this line provisions something — a
	// topic, a ConfigMap, a pod, a work unit — and a closed conversation gets
	// none of it. A closed conversation is not a place work can land, so
	// there is nothing to prune toward either.
	if conv.Phase == state.PhaseClosed {
		return r.reconcileClosed(ctx, &conv)
	}

	// AN INPUT THE BUS GAVE UP ON IS NEVER DROPPED SILENTLY (design
	// conversation-inputs-on-convoy-queues, D6). A holder that vanished without
	// reporting — its connection dropped, nobody renewed — lets the lease lapse
	// on every attempt, and the bus dead-letters the input with no report and no
	// pod-gone event for anything to hear. This pass is the one that does.
	if conv.Inflight != nil {
		if deadErr := r.noticeDeadInputs(ctx, &conv); deadErr != nil {
			return ctrl.Result{}, deadErr
		}
	}

	// A MEMBER NEVER OUTLIVES ITS PARENT. A member whose parent record is
	// gone (rolled back by a storage disturbance, or removed by a path that
	// missed it) has no root to report to and nothing to be reached from, so
	// it is closed here and left to the auto-delete clock. Only a definite
	// not-found counts: a failed read says nothing about the parent.
	if conv.CausedBy != nil && r.Router != nil {
		// By ID, not by Get-by-name: CausedBy.Parent names the parent's ID, so a
		// new conversation created under the parent's old Name is never mistaken
		// for it still existing (conversation-identity, Decision 6).
		parents, err := r.Conversations.List(ctx, state.ByID, conv.CausedBy.Parent)
		if err == nil && len(parents) == 0 {
			log.FromContext(ctx).Info("closing an orphaned member: its parent conversation no longer exists",
				"conversation", conv.Name, "parentId", conv.CausedBy.Parent)
			return ctrl.Result{}, r.Router.CloseConversationReason(ctx, &conv, "its parent conversation no longer exists")
		}
	}

	// The DEADLINE budget edge: a Coordinator-rooted conversation past its own
	// snapshotted deadline ESCALATES to a person, once per budget window, and is
	// never closed, and neither are its members. The deadline only applies until
	// the root has escalated: after that it waits on a person, and the next root
	// input opens a fresh window. This pass then carries on to dispatch, so an
	// expired budget never blocks queued inputs.
	//
	// A deadline still ahead does NOT return early: deadlineRequeue only CAPS
	// whichever requeue this pass would otherwise choose, so the reconciler is
	// guaranteed to revisit no later than the deadline itself.
	var deadlineRequeue time.Duration
	if budget := conv.Budget; budget != nil && budget.Deadline != nil && r.Router != nil && !conv.EscalatedThisWindow() {
		if !budget.Deadline.After(time.Now()) {
			digest := fmt.Sprintf("budget-exceeded: deadline (%s) passed", budget.Deadline.Format(time.RFC3339))
			if err := r.escalateBudgetExceeded(ctx, &conv, digest); err != nil {
				return ctrl.Result{}, err
			}
		} else {
			deadlineRequeue = time.Until(*budget.Deadline)
		}
	}

	// input pruning: drop processed inputs from spec, GC consumed payload objects
	if err := r.pruneProcessed(ctx, &conv); err != nil {
		return ctrl.Result{}, err
	}

	pending := dispatch.PendingInputs(&conv)
	// The queue is the OTHER place work can be waiting now that a submit no
	// longer appends to conv.Inputs (design conversation-inputs-on-convoy-
	// queues, D1/D5 — "the conversation reconciler derives phase and capacity
	// from the queue", proposal.md's own Impact table). OR'd in locally, at
	// this ONE call site, rather than widening dispatch.NeedsWorker/
	// PendingInputs' own signatures: those stay the legacy, record-only
	// reading other callers (chat/router.go's ReleaseRuntime,
	// chat/coordinate.go's refuseSpentParallelism) still use, unconverted
	// until task 4's dual-read sweep reaches them — see the hand-back's note.
	pendingOnBus, err := convinput.Pending(ctx, r.Bus, conv.Name)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("check queued inputs for %q: %w", conv.Name, err)
	}
	needsWorker := dispatch.NeedsWorker(&conv) || pendingOnBus

	// runtime pod state. Reaping an exited pod comes FIRST: it is what stops
	// the conversation counting against the cap.
	var pod corev1.Pod
	podName := runtimepod.PodName(conv.Name)
	podErr := r.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Conversations, Name: podName}, &pod)
	podExists := podErr == nil

	// An init container that exits non-zero — the workspace-sync clone among
	// them (multi-repo-workspace design D9) — used to fail the pod OUTRIGHT
	// (restartPolicy Never), reaching phase Failed in seconds, long before any
	// start deadline. Under OnFailure the kubelet restarts it in place, so the
	// pod waits in Pending and the failure is read off the init container's own
	// statuses instead (initContainerFailure); a pod that still reaches Failed
	// (an eviction, say) before the harness ever ran is the same case. Routed
	// through the SAME classification and condition as an overdue pod rather
	// than the silent "worker exited" branch below: the agent container never
	// ran, so this is a START failure whose cause is the kubelet's own
	// termination message, not an ordinary crash with nothing more to say.
	if podExists && !harnessEverRan(&pod) && startFailedEarly(&pod) {
		if err := r.reapUnstartedPod(ctx, &conv, &pod); err != nil {
			return ctrl.Result{}, err
		}
		podExists = false
	}

	if podExists && podExited(ctx, &pod) {
		// worker exited (idle TTL or crash) — delete; inflight (if any) re-dispatches
		if reapErr := r.reapExitedPod(ctx, &conv, &pod); reapErr != nil {
			return ctrl.Result{}, reapErr
		}
		podExists = false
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
	if podExists && runtimeStartOverdue(&pod, r.startDeadline(), time.Now()) {
		if err := r.reapUnstartedPod(ctx, &conv, &pod); err != nil {
			return ctrl.Result{}, err
		}
		podExists = false
	}
	// A pod that DID start clears the backoff and says so, so that a recovered
	// conversation does not keep waiting out an interval it has already earned
	// its way out of.
	if podExists && podStarted(&pod) {
		if err := r.clearRuntimeStartFailure(ctx, &conv); err != nil {
			return ctrl.Result{}, err
		}
		// The provisioning edge's own success signal: this pod reaching
		// Running proves the volume attached. If it is the one canary
		// ProbeDue let through, that is proof enough on its own — it must
		// not wait on a run to report continuity, which is the reporting
		// edge's closing path, not this one.
		if r.StorageBreaker != nil && r.StorageBreaker.ConfirmProbe(conv.Name) {
			logger.Info("canary pod started; closing the storage breaker",
				"conversation", conv.Name)
		}
	}
	// A node on its way down: hand back the pod while the handing back is still
	// orderly, so the context volume detaches before the machine goes.
	if podExists {
		released, err := r.releaseIfNodeDraining(ctx, &conv, &pod)
		if err != nil {
			return ctrl.Result{}, err
		}
		if released {
			podExists = false
		}
	}

	// Still inside the backoff after a failed start: do not recreate the pod
	// yet. Requeue for exactly as long as is left, so recovery is prompt
	// without polling.
	if !podExists && dispatch.NeedsWorker(&conv) {
		if wait := r.runtimeStartCooldown(&conv, time.Now()); wait > 0 {
			return ctrl.Result{RequeueAfter: wait}, nil
		}
	}

	// CAPACITY FIRST — before anything is provisioned. A conversation that
	// cannot be admitted gets no chat topic, no MCP ConfigMap, no pod and no
	// dispatch: suppressing the TOPIC is the point of the Pending phase, since
	// it is what stops a thousand signals from becoming a thousand chat threads
	// before anyone has looked at the first one. A conversation needing no
	// worker skips the gate entirely — it costs nothing and waits for nothing.
	// STORAGE BEFORE CAPACITY. While context storage is being treated as an
	// outage, provisioning a pod only reproduces the failure and burns the
	// volume's patience — 466 failed attaches in fifteen hours is what that
	// looks like. Hold the work instead: the input stays pending, the
	// conversation stays Pending with a reason that says STORAGE rather than
	// queue, and nothing is failed.
	//
	// One canary is let through per probe interval. Its own pod reaching
	// Running is what closes the breaker (see the podStarted check above) —
	// the provisioning edge cannot wait on a run to report success, because
	// with no pod there is no run.
	if needsWorker && !podExists && r.StorageBreaker != nil {
		if open, since := r.StorageBreaker.Open(); open {
			if !r.StorageBreaker.ProbeDue(time.Now()) {
				return ctrl.Result{RequeueAfter: 30 * time.Second},
					r.enterPendingFor(ctx, &conv, ReasonStorageUnavailable,
						"context storage has been unreachable across this install since "+
							since.Format(time.RFC3339)+"; work is held, not failed")
			}
			r.StorageBreaker.Probing(conv.Name)
			logger.Info("letting one canary attempt through to re-test context storage",
				"conversation", conv.Name)
		}
	}

	if needsWorker && !podExists {
		admitted, err := r.admit(ctx, &conv)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !admitted {
			return ctrl.Result{RequeueAfter: 30 * time.Second}, r.enterPending(ctx, &conv)
		}
	}

	// chat topics: enqueue asynchronously, one ensure-topic per bound channel
	// still missing its thread binding; ids land via op completion (status
	// patch), which re-triggers reconciliation. Requeue as a fallback — op ids
	// are stable per conversation×channel, so re-enqueues dedup.
	topicPending := false
	// Everything that talks to a chat channel shares ONE short budget, so a
	// command bus that cannot accept a message costs this reconcile seconds,
	// not its whole deadline. Starting the agent comes after these steps and
	// must never wait on them: delivery is meant to run in PARALLEL with
	// dispatch, never ahead of it.
	chatCtx, cancelChat := context.WithTimeout(ctx, r.chatBudget())
	defer cancelChat()
	if r.Ops != nil {
		waiting, err := r.ensureTopics(chatCtx, &conv)
		if err != nil {
			logger.Error(err, "ensureTopics enqueue (continuing chat-less)")
		}
		topicPending = waiting
		// Every thread entry — the reopen notice, the escalation digest, each
		// input and each run's reply — goes through ONE function, in the order
		// it happened (design D-15). After ensureTopics on purpose: the
		// un-archive is claimed before a notice, so it lands somewhere that can
		// take it. Input delivery is PARALLEL to dispatch rather than sequenced
		// with it: the human reads the event while the agent is already
		// working, and a run that hangs or dies still leaves the thread saying
		// what happened. The op ids are stable, so re-deriving everything on
		// every pass is the BACKSTOP that makes a delivery derivable rather
		// than queue-resident.
		r.fanOutThread(chatCtx, &conv, runs)
	}
	// The BACKSTOP for a member's result reaching its parent
	// (coordination-loop): the FAST PATH in `/work/done` marks a run
	// RoutedToParent once its append succeeds, and this re-derives any it
	// missed — a manager restart between the two, or a conflict the fast path
	// gave up retrying. Independent of chat topics entirely: a caused
	// conversation binds no channel, so this must not be gated on r.Ops.
	if r.Router != nil {
		if err := r.deliverMemberResults(chatCtx, &conv, runs); err != nil {
			logger.Error(err, "re-deriving unrouted member results")
		}
	}

	if needsWorker && !podExists {
		created, err := r.createRuntimePod(ctx, &conv)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !created { // cap re-checked against a fresh list and lost the race
			return ctrl.Result{RequeueAfter: 30 * time.Second}, r.enterPending(ctx, &conv)
		}
	}

	// phase bookkeeping
	phase := state.PhaseIdle
	if conv.Inflight != nil {
		phase = state.PhaseWorking
	} else if len(pending) > 0 || pendingOnBus {
		phase = state.PhaseQueued
	}
	if err := r.setPhase(ctx, &conv, phase); err != nil {
		return ctrl.Result{}, err
	}

	if topicPending {
		return capRequeue(ctrl.Result{RequeueAfter: 15 * time.Second}, deadlineRequeue), nil
	}
	if needsWorker {
		return capRequeue(ctrl.Result{RequeueAfter: 60 * time.Second}, deadlineRequeue), nil
	}
	result, err := r.autoClose(ctx, &conv, runs, podExists)
	if conv.Inflight != nil {
		// Nothing else wakes this pass when a held input dies of lapsed
		// leases: no event is written for it. Look again while one is held.
		result = capRequeue(result, deadInputCheckEvery)
	}
	if !podExists {
		result = capRequeue(result, r.heldInputRevisit(ctx, &conv))
	}
	return capRequeue(result, deadlineRequeue), err
}

// heldInputRevisitSlack is added to the moment a held or delayed input becomes
// claimable, so the revisit lands after the bus counts it so.
const heldInputRevisitSlack = 250 * time.Millisecond

// heldInputRevisit is how long until conv's head input becomes claimable, when
// it is held by a claim or waiting out a failed attempt's delay; zero means no
// revisit is needed. Called only for a conversation with no pod. Time alone makes such an
// input claimable and the bus writes no event for it, so a conversation whose
// pod is gone would otherwise stay with work waiting and nothing to run it.
// With a pod, that pod's own consumer asks again. A failed read schedules
// nothing: the next event repeats the question.
func (r *ConversationReconciler) heldInputRevisit(ctx context.Context, conv *state.ConversationRecord) time.Duration {
	if r.Bus == nil {
		return 0
	}
	wait, held, err := convinput.ReadyIn(ctx, r.Bus, conv.Name, time.Now())
	if err != nil {
		log.FromContext(ctx).Info("reading when the held input of a conversation becomes claimable", "conversation", conv.Name, "error", err.Error())
		return 0
	}
	if !held {
		return 0
	}
	return wait + heldInputRevisitSlack
}

// deadInputCheckEvery is how often a conversation holding an input looks for
// the bus having dead-lettered it. A lapsed lease writes no event the
// reconciler hears, so the check is a timer; the bus-wide lease and the
// family's backoff put five lapsed attempts several minutes apart, so a
// minute is prompt and cheap.
const deadInputCheckEvery = time.Minute

// capRequeue bounds a reconcile result's requeue to at most `extra`, when
// `extra` is set — the mechanism a Coordinator-rooted conversation's own
// deadline uses to guarantee a revisit no later than the deadline itself,
// without pre-empting whatever sooner requeue the rest of this pass already
// chose.
func capRequeue(result ctrl.Result, extra time.Duration) ctrl.Result {
	if extra <= 0 {
		return result
	}
	if result.RequeueAfter <= 0 || extra < result.RequeueAfter {
		result.RequeueAfter = extra
	}
	return result
}

// autoClose closes a FINISHED conversation that has been idle for the window,
// and requeues for the moment it expires when it has not.
//
// Self-scheduled rather than swept: the reconciler is already invoked per
// conversation with exactly the state this decision needs, so a periodic List
// would re-read everything to act on almost nothing — and would produce the
// burst the requeue avoids.
func (r *ConversationReconciler) autoClose(ctx context.Context, conv *state.ConversationRecord,
	runs []state.Run, podExists bool) (ctrl.Result, error) {

	if !r.AutoCloseEnabled || r.AutoCloseIdleAge <= 0 || r.Router == nil {
		return ctrl.Result{}, nil
	}
	if !finished(conv, runs, podExists) {
		return ctrl.Result{}, nil
	}
	idle := time.Since(lastActivity(conv, runs))
	if idle < r.AutoCloseIdleAge {
		return ctrl.Result{RequeueAfter: jitter(r.AutoCloseIdleAge - idle)}, nil
	}
	log.FromContext(ctx).Info("auto-closing an idle finished conversation",
		"conversation", conv.Name, "idleFor", idle.Round(time.Minute), "window", r.AutoCloseIdleAge)
	return ctrl.Result{}, r.autoCloseConversation(ctx, conv, idle)
}

// escalateBudgetExceeded hands a root that outran its deadline to a person. It
// closes nothing, so no cascade is enqueued: members stay alive and idle for
// the next root input, which opens a fresh budget window.
func (r *ConversationReconciler) escalateBudgetExceeded(ctx context.Context, conv *state.ConversationRecord, digest string) error {
	return r.Router.EscalateBudgetExceeded(ctx, conv, digest)
}

func (r *ConversationReconciler) autoCloseConversation(ctx context.Context, conv *state.ConversationRecord, idle time.Duration) error {
	if r.Bus == nil {
		return r.Router.AutoCloseConversation(ctx, conv, idle)
	}
	rootReq := commandbus.SubmitRequest{
		Queue:     convtask.Queue,
		CommandID: commandbus.CommandID("auto-close:" + conv.Name),
		Key:       commandbus.Key(conv.Name),
		Payload: convtask.Payload{
			Verb: convtask.VerbClose, Conversation: conv.Name,
			CloseKind: convtask.CloseAuto, IdleForMS: idle.Milliseconds(),
		}.Encode(),
	}
	// A plain auto-close's cascade members carry no reason verbatim either
	// (closeConversation's own cascadeCloseMembers call never did) — "" to
	// match.
	return r.submitCloseCascade(ctx, conv.ID, conv.Name, "", rootReq)
}

// submitCloseCascade lists rootID's own causedBy subtree
// (chat.Router.Descendants) and submits one CascadeMember task per LIVE
// descendant (convtask.CloseMemberRequests) ahead of rootReq, in order —
// this reconciler's own analogue of httpapi's closeCascadeRequests, over
// the same commandbus.Bus.Submit loop since there is no accept-time
// invocationId to mint here (nothing is reporting back to an HTTP caller).
// rootID resolves the subtree (conversation-identity Decision 6: causedBy
// holds ID, not Name); rootName is still what the built tasks display and
// key on, since every "conv" verb's Key/Payload stays Name throughout.
func (r *ConversationReconciler) submitCloseCascade(ctx context.Context, rootID, rootName, reason string, rootReq commandbus.SubmitRequest) error {
	descendants, err := r.Router.Descendants(ctx, rootID)
	if err != nil {
		return err
	}
	reqs := append(convtask.CloseMemberRequests(rootID, rootName, reason, descendants), rootReq)
	for _, req := range reqs {
		if _, err := r.Bus.Submit(ctx, req); err != nil {
			return err
		}
	}
	return nil
}

// finished reports whether a conversation has nothing left to do. It gates
// autoclose and nothing else.
//
// The delivery clause is not decoration: a conversation reaches Idle the
// instant POST /work/done records the result, while the reply may still be an
// unclaimed send op. A long window makes that unlikely, not impossible — an
// adapter down for the length of the window is exactly when it happens — and
// closing then archives the thread out from under the answer.
func finished(conv *state.ConversationRecord, runs []state.Run, podExists bool) bool {
	if conv.Phase != state.PhaseIdle {
		return false
	}
	if dispatch.NeedsWorker(conv) || podExists {
		return false
	}
	return allRunsDelivered(conv, runs)
}

// allRunsDelivered reports whether every recorded run reached every bound
// channel. A conversation with no bound channels is trivially delivered — there
// is no thread for an answer to be owed to.
func allRunsDelivered(conv *state.ConversationRecord, runs []state.Run) bool {
	if len(conv.ChannelRefs) == 0 {
		return true
	}
	for i := range runs {
		run := &runs[i]
		if !run.DeliveryTracked {
			continue // pre-upgrade run: backfilled as delivered, never sent
		}
		for _, ref := range conv.ChannelRefs {
			if !run.DeliveredTo(ref) {
				return false
			}
		}
	}
	return true
}

// lastActivity is the autoclose window's origin: the most recent thing that
// happened, falling back to creation only for a conversation that never ran.
//
// Idle time, never lifetime. A creation clock would close a conversation that
// answered an hour ago simply because it was opened last week, which is the one
// outcome nobody asks for. This is the same instant the console shows as the
// conversation's age, so the list and the behaviour agree.
func lastActivity(conv *state.ConversationRecord, runs []state.Run) time.Time {
	var last time.Time
	note := func(t time.Time) {
		if t.After(last) {
			last = t
		}
	}
	if conv.LastActivity != nil {
		note(*conv.LastActivity)
	}
	// conv.Inputs (the deprecated legacy record, design
	// conversation-inputs-on-convoy-queues D4/D11) is never read here any
	// more: autoClose only runs once dispatch.NeedsWorker is false, which
	// — by PendingInputs' own construction — already means every legacy
	// entry still on the record (if any) is already in ProcessedInputIDs,
	// so its ReceivedAt can only be EARLIER than the run that consumed it,
	// which runs[i].Inputs below already covers. On the live queue path
	// there is no record-side equivalent to read at all: a settled input
	// leaves the bus entirely, and runs[i].Inputs is where its ReceivedAt
	// survives, bounded by the same RunHistoryLimit the legacy path's own
	// ProcessedInputIDs bound approximated.
	for i := range runs {
		for j := range runs[i].Inputs {
			if t := runs[i].Inputs[j].ReceivedAt; t != nil { //nolint:gosec // j ranges over runs[i].Inputs itself, always in bounds
				note(*t)
			}
		}
		if f := runs[i].FinishedAt; f != nil {
			note(*f)
		}
	}
	// Creation is the FALLBACK, not a floor: a conversation that has run is
	// measured from its work, never from when it was opened. Taking the max
	// with creation instead would make a freshly-adopted conversation look busy
	// for a whole window because the object is young.
	if last.IsZero() {
		return conv.CreatedAt
	}
	return last
}

// FinalizerCloseTopics holds a deleting conversation just long enough to
// archive its chat threads.
const FinalizerCloseTopics = "agentops.dev/close-topics"

// DefaultCloseTopicGrace bounds how long deletion may wait on close-topic ops.
// An adapter that is down, or one that does not implement the kind, must never
// wedge a deletion — after this the finalizer is released and the thread is
// left open, which a person can fix by hand.
const DefaultCloseTopicGrace = 2 * time.Minute

func (r *ConversationReconciler) closeGrace() time.Duration {
	if r.CloseTopicGrace > 0 {
		return r.CloseTopicGrace
	}
	return DefaultCloseTopicGrace
}

// startDeadline is how long a runtime pod may sit without reaching Running.
func (r *ConversationReconciler) startDeadline() time.Duration {
	if r.RuntimeStartDeadline > 0 {
		return r.RuntimeStartDeadline
	}
	return DefaultRuntimeStartDeadline
}

// runtimeStartCooldown reports how much of the post-failure backoff is left.
// Derived from the failure count and the last failure stamp — never stored —
// so nothing can disagree about when the next attempt is due.
func (r *ConversationReconciler) runtimeStartCooldown(conv *state.ConversationRecord, now time.Time) time.Duration {
	last := conv.LastRuntimeStartFailure
	if last == nil || conv.RuntimeStartFailures <= 0 {
		return 0
	}
	elapsed := now.Sub(*last)
	if wait := runtimeStartBackoff(conv.RuntimeStartFailures) - elapsed; wait > 0 {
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
func (r *ConversationReconciler) reapUnstartedPod(ctx context.Context, conv *state.ConversationRecord, pod *corev1.Pod) error {
	fail := classifyStuckPod(pod)
	logger := log.FromContext(ctx)
	logger.Info("reaping a runtime pod that never started",
		"conversation", conv.Name, "pod", pod.Name,
		"reason", fail.Reason, "storageAttributable", fail.Storage, "evidence", fail.Message)

	// GracePeriodSeconds(0), as every other runtime-pod release does: the pod
	// never started, so there is no process to drain — and a pod lingering
	// through a grace period is a pod still holding the slot this reap exists
	// to free.
	if err := r.Delete(ctx, pod, client.GracePeriodSeconds(0)); err != nil && !apierrors.IsNotFound(err) {
		return err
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
	return controllerutil.SetControllerReference(r.ownerOf(conv), obj, r.Scheme)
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
				Reason:  ReasonStarted,
				Message: "runtime pod is running",
			})
		}
	})
}

// reconcileClosed is the whole of a closed conversation's lifecycle: tear down
// what costs something, archive the threads, and stop.
//
// The teardown is the SAME teardown deletion used to get for free through
// ownerRef GC — the runtime pod and the MCP ConfigMap — done explicitly now
// that the object survives its close. Releasing the pod is what returns the
// capacity slot, so a Pending conversation is admitted on the next pass.
//
// Archiving here rather than in the finalizer is what retires close-topic's
// status as the one non-derivable op. It was the exception only because it was
// enqueued while the object was disappearing; the object now survives, so a
// thread missing from status.threadsArchived is an archive still owed, and this
// pass re-derives it after any restart. The op id is stable per
// conversation×channel, so enqueueing on every pass dedups.
func (r *ConversationReconciler) reconcileClosed(ctx context.Context, conv *state.ConversationRecord) (ctrl.Result, error) {
	if err := r.releaseWorkload(ctx, conv); err != nil {
		return ctrl.Result{}, err
	}
	if conv.Inflight != nil || conv.RuntimePod != "" {
		// Second site D4/3.4 names beyond the pod-crash path above: a run
		// still inflight when /close landed (its report never arrived, or
		// arrived after Closed already won't un-close) leaves a claim nothing
		// will ever settle now that the workload is torn down.
		if err := r.failInflightClaim(ctx, conv.Inflight, "conversation closed while a run was inflight"); err != nil {
			return ctrl.Result{}, err
		}
		if err := state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
			c.Inflight = nil
			c.RuntimePod = ""
		}); err != nil {
			return ctrl.Result{}, err
		}
	}

	if r.Ops != nil {
		for _, t := range conv.Threads {
			// No topic was ever created on this channel when ThreadID is empty —
			// ensure-topic never succeeded. There is nothing to close yet, and an
			// op carrying an empty thread id can only ever be rejected (every
			// adapter's close-topic handler validates it), so enqueueing it would
			// retry forever and log an error every pass. Leave it unarchived: the
			// next pass re-evaluates, and a later successful ensure-topic enqueues
			// close-topic normally once a real thread id exists.
			if conv.ThreadArchived(t.Channel) || t.ThreadID == "" {
				continue
			}
			// a gone channel has nothing left to archive on it
			if ch := r.servingChannel(ctx, t.Channel); ch != nil {
				cctx, cancel := context.WithTimeout(ctx, r.chatBudget())
				r.Ops.EnqueueCloseTopic(cctx, ch, t.ThreadID, conv)
				cancel()
			}
		}
	}
	return r.autoDelete(ctx, conv)
}

// servingChannel reads a Channel that names an adapter, or nil when it is gone
// or names none.
func (r *ConversationReconciler) servingChannel(ctx context.Context, name string) *agentopsv1alpha1.Channel {
	var ch agentopsv1alpha1.Channel
	if err := r.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: name}, &ch); err != nil || ch.Spec.Adapter == "" {
		return nil
	}
	return &ch
}

// enqueueDeleteConversations tells every serving thread the conversation is
// gone and reports whether any such op is still pending.
func (r *ConversationReconciler) enqueueDeleteConversations(ctx context.Context, conv *state.ConversationRecord) bool {
	outstanding := false
	for _, t := range conv.Threads {
		ch := r.servingChannel(ctx, t.Channel) // gone or adapterless: nobody left to tell
		if ch == nil {
			continue
		}
		// delete-conversation, NOT close-topic — whether or not this
		// conversation was closed first. A closed conversation's threads
		// were told it could be reopened; deletion makes that false, and
		// correcting it is the whole point. Sending both would leave an
		// adapter guessing whether the pair meant one ending or two.
		dctx, cancel := context.WithTimeout(ctx, r.chatBudget())
		r.Ops.EnqueueDeleteConversation(dctx, ch, t.ThreadID, conv)
		cancel()
		if r.Ops.Pending(chat.DeleteConversationOpID(conv.Name, conv.ID, t.Channel)) {
			outstanding = true
		}
	}
	return outstanding
}

// releaseWorkload deletes a conversation's runtime pod and MCP ConfigMap,
// explicitly, on close and on delete (state-store design D-7). The owner
// reference SetControllerReference puts on both stays as a second net, but
// it only works while the owner is a Kubernetes object — and envtest runs no
// garbage collector — so the release must not depend on it.
//
// Grace 0: the run, if any, was abandoned and nobody is waiting for its
// output, so a graceful shutdown would only hold the capacity slot longer.
// Absence is not an error: both are routinely already gone.
func (r *ConversationReconciler) releaseWorkload(ctx context.Context, conv *state.ConversationRecord) error {
	pod := &corev1.Pod{}
	pod.Namespace, pod.Name = r.Namespaces.Conversations, runtimepod.PodName(conv.Name)
	if err := r.Delete(ctx, pod, client.GracePeriodSeconds(0)); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	cm := &corev1.ConfigMap{}
	cm.Namespace, cm.Name = r.Namespaces.Conversations, convMCPConfigMapName(conv.Name)
	if err := r.Delete(ctx, cm); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return nil
}

// autoDelete reclaims a conversation that has been CLOSED for longer than the
// window, and requeues for the moment it expires when it has not.
//
// Measured from status.closedAt, so a reopen — which clears that stamp — stops
// the clock. Applies to Closed conversations only: a never-closed conversation
// is never auto-deleted however idle it is, because the two stages are separate
// decisions with separate flags.
func (r *ConversationReconciler) autoDelete(ctx context.Context, conv *state.ConversationRecord) (ctrl.Result, error) {
	if !r.AutoDeleteEnabled || r.AutoDeleteClosedAge <= 0 || conv.ClosedAt == nil {
		return ctrl.Result{}, nil
	}
	elapsed := time.Since(*conv.ClosedAt)
	if elapsed < r.AutoDeleteClosedAge {
		return ctrl.Result{RequeueAfter: jitter(r.AutoDeleteClosedAge - elapsed)}, nil
	}
	log.FromContext(ctx).Info("auto-deleting a long-closed conversation",
		"conversation", conv.Name, "closedFor", elapsed.Round(time.Minute), "window", r.AutoDeleteClosedAge)
	if r.Router != nil {
		// Members go first, leaves to root, so no member outlives its parent.
		return ctrl.Result{}, r.Router.DeleteTree(ctx, conv.Name)
	}
	return ctrl.Result{}, r.Conversations.Delete(ctx, state.Key(conv.Name))
}

// jitter spreads a requeue by up to 10%, so an install whose conversations all
// become eligible at manager start does not act on them in one instant. The
// first pass on an established backlog is the dangerous one: every close
// enqueues a farewell and a close-topic op per bound thread.
func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return time.Second
	}
	return d + time.Duration(rand.Int63n(int64(d/10)+1))
}

// finalizeClose tells a deleting conversation's threads that it is gone, then
// lets go.
//
// EVERY deletion takes this path — autodelete, a surface's delete verb, and a
// direct `kubectl delete` — and every one of them owes the bound threads a
// correction, because a closed conversation's last word to them was that it
// could be reopened.
//
// Enqueueing on every pass is safe — the op id is stable per
// conversation×channel, so it dedups against both the pending op and the
// completed one.
func (r *ConversationReconciler) finalizeClose(ctx context.Context, conv *state.ConversationRecord) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	if !slices.Contains(conv.Finalizers, FinalizerCloseTopics) {
		return ctrl.Result{}, nil
	}

	// Free the slot now rather than at the end of the grace: /close on a
	// working conversation abandons the run, and a pod nobody is waiting on
	// must not hold capacity for two more minutes.
	if err := r.releaseWorkload(ctx, conv); err != nil {
		return ctrl.Result{}, err
	}

	outstanding := false
	if r.Ops != nil {
		outstanding = r.enqueueDeleteConversations(ctx, conv)
	}
	if outstanding && time.Since(*conv.DeletionRequestedAt) < r.closeGrace() {
		return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
	}
	if outstanding {
		logger.Info("close-topic grace expired; releasing the conversation with threads still open",
			"conversation", conv.Name)
	}
	// The conversation is about to go. What it owns outside its record goes
	// with it, by the manager's own act: nothing may depend on a garbage
	// collector, which envtest does not run and a state store need not have.
	//
	// Blobs are released BEFORE the purge below (design
	// conversation-inputs-on-convoy-queues, D10): Purge discards the queue
	// entries themselves, and a Peek after that sees nothing — so reading
	// what is still waiting has to happen while it is still there to read.
	if err := r.releaseInputBlobs(ctx, conv); err != nil {
		return ctrl.Result{}, err
	}
	// The conversation's own key on the input queue goes with it too (design
	// D5): a conversation is one Key, so this discards only ITS waiting
	// messages and removes its convoy queue machinery. Guarded on r.Bus for
	// the same reason every other Bus call in this file is — a test wiring
	// none still exercises the rest of delete.
	if r.Bus != nil {
		if err := r.Bus.Purge(ctx, convinput.Queue, commandbus.Key(conv.Name)); err != nil {
			return ctrl.Result{}, fmt.Errorf("purge queued inputs of %q: %w", conv.Name, err)
		}
	}
	err := state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		c.Finalizers = slices.DeleteFunc(c.Finalizers, func(f string) bool { return f == FinalizerCloseTopics })
	})
	return ctrl.Result{}, state.IgnoreNotFound(err)
}

// failVanishedRun ends the run whose pod is gone: the attempt is recorded on
// the conversation as a failed run with its attempt number, and the claim goes
// back to the queue at once — a dead pod needs no backoff to recover. The last
// attempt dead-letters the input and tells the person (chat.Router
// FailInputAttempt). A reconciler wired with no Router only releases the claim.
// A claim that is no longer the live one is nothing to do: a late report or
// the lease itself already ended it.
func (r *ConversationReconciler) failVanishedRun(ctx context.Context, conv *state.ConversationRecord) error {
	inf := conv.Inflight
	if r.Router == nil || inf == nil {
		return r.failInflightClaim(ctx, inf, detailPodGone)
	}
	err := r.Router.FailInputAttempt(ctx, conv, inf, chat.AttemptFailure{
		Reason: chat.ReasonPodGone, Detail: detailPodGone, Timing: chat.Immediate,
	})
	if err != nil && !errors.Is(err, commandbus.ErrLeaseLost) {
		return fmt.Errorf("fail the run of a vanished pod on %q: %w", conv.Name, err)
	}
	return nil
}

const detailPodGone = "runtime pod exited mid-run"

// noticeDeadInputs records the final failed run and tells the person, once, for
// each of conv's inputs the bus dead-lettered (chat.Router.NoticeDeadInput is
// idempotent, so a repeat pass says nothing). When the dead input is the one
// conv.Inflight still names, that run is over — its claim is gone — so it is
// cleared and the conversation is free to run what comes next; the pod's own
// consumer finds its renewal refused and cancels. The conversation stays open.
func (r *ConversationReconciler) noticeDeadInputs(ctx context.Context, conv *state.ConversationRecord) error {
	if r.Router == nil || r.Bus == nil {
		return nil
	}
	dead, err := convinput.Dead(ctx, r.Bus, conv.Name)
	if err != nil {
		return fmt.Errorf("look for dead inputs of %q: %w", conv.Name, err)
	}
	inflightDead := false
	for i := range dead {
		if _, err := r.Router.NoticeDeadInput(ctx, conv, dead[i]); err != nil {
			return fmt.Errorf("record dead input %s of %q: %w", dead[i].UID, conv.Name, err)
		}
		inflightDead = inflightDead || (conv.Inflight != nil && conv.Inflight.TaskUID == dead[i].UID)
	}
	if !inflightDead {
		return nil
	}
	return state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		c.Inflight = nil
	})
}

// failInflightClaim hands back, at once and with no backoff, the bus claim
// inf's run held (design conversation-inputs-on-convoy-queues, D4/D6): called
// just before inf is cleared from the record at both sites that discover its
// pod is gone with nothing left to report the run's outcome — a crash mid-run,
// and a run still inflight when the conversation closed. Left merely cleared,
// the claim would sit Running until the lease lapsed on its own; a holder
// known to be gone has nobody a delay would give room to recover. A bus with
// no Release falls back to Fail, whose backoff is the queue's own. detail is
// recorded on the task for a human reading /state/tasks. ErrLeaseLost means
// the claim was already settled or failed by something else — a race with a
// late, genuine completion report — and is not an error here either, for the
// same reason it is not one in httpapi's settleClaim.
func (r *ConversationReconciler) failInflightClaim(ctx context.Context, inf *state.InflightRun, detail string) error {
	if r.Bus == nil || inf == nil || inf.TaskUID == "" {
		return nil
	}
	token, err := convinput.HeldLease(ctx, r.Bus, inf)
	if err == nil {
		err = r.releaseOrFail(ctx, inf.TaskUID, token, detail)
	}
	if err != nil && !errors.Is(err, commandbus.ErrLeaseLost) {
		return fmt.Errorf("fail claim %s (%s): %w", inf.TaskUID, detail, err)
	}
	return nil
}

func (r *ConversationReconciler) releaseOrFail(ctx context.Context, taskUID, token, detail string) error {
	if releaser, ok := r.Bus.(commandbus.Releaser); ok {
		return releaser.Release(ctx, taskUID, token, detail)
	}
	return r.Bus.Fail(ctx, taskUID, token, commandbus.CodeUnavailable, detail)
}

// releaseInputBlobs deletes the out-of-line body of every input still queued
// on conv — read through convinput.All now (design
// conversation-inputs-on-convoy-queues, D10), not conv.Inputs, since a
// submit no longer appends there. An input already consumed had its blob
// removed when it was pruned (pruneProcessed), so what the queue still names
// is exactly what a deleted conversation would otherwise leave behind.
// Deleting a blob that is already gone is not an error, so a retry after a
// partial pass is safe.
//
// convinput.All sees every live task of this key, not only the head Waiting
// (and Peek) can see, through commandbus.KeyLister — this is the one caller
// that cannot settle for the head-only view: Purge, called right after this
// returns, discards the WHOLE key in the same pass, and once the
// conversation is gone there is no later pass left to catch a blob behind
// an unsettled head. A bus with no KeyLister to offer falls back to the
// head-only view, same gap as before on that backend (see also
// internal/httpapi/state.go's own note on the same limitation for
// /state/conversations, which only ever reads, never deletes).
func (r *ConversationReconciler) releaseInputBlobs(ctx context.Context, conv *state.ConversationRecord) error {
	for _, in := range conv.Inputs {
		if in.PayloadRef == "" {
			continue
		}
		if err := r.Blobs.Delete(ctx, in.PayloadRef); err != nil {
			return fmt.Errorf("release the blob of input %q of %q: %w", in.ID, conv.Name, err)
		}
	}
	waiting, err := convinput.All(ctx, r.Bus, conv.Name)
	if err != nil {
		return fmt.Errorf("read queued inputs of %q: %w", conv.Name, err)
	}
	for _, in := range waiting {
		if in.PayloadRef == "" {
			continue
		}
		if err := r.Blobs.Delete(ctx, in.PayloadRef); err != nil {
			return fmt.Errorf("release the queued blob of input %q of %q: %w", in.ID, conv.Name, err)
		}
	}
	return nil
}

// liveRuntimePods lists the runtime pods that consume capacity: Running or
// Pending. A pod that has exited holds nothing.
func (r *ConversationReconciler) liveRuntimePods(ctx context.Context, ns string) ([]corev1.Pod, error) {
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(ns),
		client.MatchingLabels{runtimepod.LabelApp: runtimepod.LabelAppValue}); err != nil {
		return nil, err
	}
	var live []corev1.Pod
	for _, p := range pods.Items {
		if p.Status.Phase == corev1.PodRunning || p.Status.Phase == corev1.PodPending {
			live = append(live, p)
		}
	}
	return live, nil
}

// waitingFIFO is the conversations of pool p waiting for a worker, oldest
// first.
//
// The waiting set is defined by PODS, not by phase: a conversation that
// needs a worker and holds none is waiting, whether it has been marked
// Pending yet or has only just been created. Keying on phase would let a
// brand-new conversation reconciled first jump an older one.
func (r *ConversationReconciler) waitingFIFO(all []state.ConversationRecord, hasPod map[string]bool, p pool) []state.ConversationRecord {
	now := time.Now()
	var waiting []state.ConversationRecord
	for i := range all {
		c := &all[i]
		if poolOf(*c, nil) != p {
			continue
		}
		if c.DeletionRequestedAt != nil || hasPod[c.ID] || !dispatch.NeedsWorker(c) {
			continue
		}
		// Closed is inert: it will never be given a pod, so leaving it in the
		// waiting set would let a conversation nobody will ever admit sit ahead
		// of a Pending one in FIFO order and starve it. Its inputs, if it was
		// closed holding any, stay on the object untouched — they are part of
		// the record a reopen restores, not work owed.
		//
		// A conversation still serving out a start-failure backoff will not be
		// given a pod on this pass, so it must not hold the FIFO head either.
		// Leaving it there reproduces the outage this whole mechanism exists to
		// end, one layer up: the oldest conversation cannot start, and every
		// conversation behind it waits on a slot nobody is going to take.
		if c.Phase == state.PhaseClosed || r.runtimeStartCooldown(c, now) > 0 {
			continue
		}
		waiting = append(waiting, *c)
	}
	sort.Slice(waiting, func(i, j int) bool {
		if !waiting[i].CreatedAt.Equal(waiting[j].CreatedAt) {
			return waiting[i].CreatedAt.Before(waiting[j].CreatedAt)
		}
		return waiting[i].Name < waiting[j].Name // stable tiebreak within a second
	})
	return waiting
}

// admit decides whether this conversation may take a capacity slot now, IN
// ITS OWN POOL (separate-member-slot-pool design D-1/D-2) — conversations
// and members never compete for the same slot, and a full pool never blocks
// the other.
//
// Both halves come from the same two lists every conversation reads — the live
// runtime pods of its pool and the pool's own conversations waiting for one —
// so admission order is stable across reconciles without a leader-elected
// scheduler or a queue object. Order is FIFO by creation time, full stop: no
// priority, no fairness classes between pipelines.
//
// A slot counts as free when the pool's cap is not reached, or when a live
// pod of that SAME pool is EVICTABLE (its conversation has nothing inflight
// and nothing queued) — createRuntimePod does the eviction, and admitting on
// that basis is what keeps a burst from blocking behind a worker that is
// doing nothing.
func (r *ConversationReconciler) admit(ctx context.Context, conv *state.ConversationRecord) (bool, error) {
	p := poolOf(*conv, nil)
	live, free, err := r.freeSlots(ctx, p)
	if err != nil {
		return false, err
	}
	// Keyed by the pod's conversation-ID label, never its Name label: a pod
	// outliving its deleted conversation must not be read as a same-named
	// conversation's own pod (conversation-identity).
	hasPod := map[string]bool{}
	for _, pd := range live {
		if id := pd.Labels[runtimepod.LabelConversationID]; id != "" {
			hasPod[id] = true
		}
	}

	if free <= 0 {
		free = r.evictableCount(ctx, live)
	}
	if free <= 0 {
		return false, nil
	}

	all, err := r.Conversations.List(ctx, state.ByAll, "")
	if err != nil {
		return false, err
	}
	waiting := r.waitingFIFO(all, hasPod, p)
	for i := range waiting {
		if waiting[i].Name == conv.Name {
			return i < free, nil
		}
	}
	// Not in the list (a stale cache read of our own inputs) — the fresh
	// re-check in createRuntimePod is the backstop.
	return len(waiting) < free, nil
}

// conversationForPod resolves a live runtime pod to its conversation through
// the ID label, never the Name label — a pod of a deleted conversation must
// not be adopted by a new one created under the same Name
// (conversation-identity, Decision 7). ok is false when the label is absent
// or no record carries that ID.
func (r *ConversationReconciler) conversationForPod(ctx context.Context, p *corev1.Pod) (state.ConversationRecord, bool, error) {
	id := p.Labels[runtimepod.LabelConversationID]
	if id == "" {
		return state.ConversationRecord{}, false, nil
	}
	list, err := r.Conversations.List(ctx, state.ByID, id)
	if err != nil || len(list) == 0 {
		return state.ConversationRecord{}, false, err
	}
	return list[0], true, nil
}

// evictableCount reports how many of the given live pods could be freed for
// waiting work: those whose conversation has nothing inflight and nothing
// queued. Eviction deletes only the pod — the conversation and its session
// survive and it gets a fresh pod on its next input. Pool-blind: the caller
// passes a list already scoped to one pool (freeSlots/splitPools), so this
// never reaches across pools.
func (r *ConversationReconciler) evictableCount(ctx context.Context, live []corev1.Pod) int {
	n := 0
	for i := range live {
		c, ok, err := r.conversationForPod(ctx, &live[i])
		if err != nil || !ok {
			continue
		}
		if !dispatch.NeedsWorker(&c) {
			n++
		}
	}
	return n
}

// enterPending parks an unadmitted conversation and tells the person waiting,
// ONCE. The phase is patched before the notice so a reconcile storm cannot
// produce a second one; a notice lost to a crash in that window is preferable
// to a channel repeating itself every 30 seconds.
// ReasonStorageUnavailable marks a conversation held because context storage
// is unreachable, as opposed to one waiting for a capacity slot.
//
// The two look identical from outside — a queue that has stopped moving — and
// demand opposite responses: one is "wait", the other is "your storage is
// broken". Fifteen hours were lost to not being able to tell them apart.
const ReasonStorageUnavailable = "StorageUnavailable"

// enterPendingFor holds a conversation in Pending and records WHY on the
// RuntimeStarted condition, so a queue that has stopped moving explains itself
// where an operator is already looking.
func (r *ConversationReconciler) enterPendingFor(ctx context.Context, conv *state.ConversationRecord, reason, message string) error {
	// Written only on an actual change: Mutate skips a write that changes nothing.
	if err := state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		c.SetCondition(state.Condition{
			Type:    ConditionRuntimeStarted,
			Status:  state.ConditionFalse,
			Reason:  reason,
			Message: message,
		})
	}); err != nil {
		return err
	}
	return r.enterPending(ctx, conv)
}

func (r *ConversationReconciler) enterPending(ctx context.Context, conv *state.ConversationRecord) error {
	if conv.Phase == state.PhasePending {
		return nil
	}
	if err := r.setPhase(ctx, conv, state.PhasePending); err != nil {
		return err
	}
	r.notifyQueued(ctx, conv)
	return nil
}

// notifyQueued posts one "waiting for capacity" notice for a conversation that
// just entered Pending. A pending conversation usually has NO thread — that is
// what the phase suppresses — so the notice goes to the originating channel's
// general surface; a conversation that already earned a thread on an earlier
// admission is told there instead, where the person is looking.
func (r *ConversationReconciler) notifyQueued(ctx context.Context, conv *state.ConversationRecord) {
	if r.Ops == nil || len(conv.ChannelRefs) == 0 {
		return
	}
	ref := conv.ChannelRefs[0]
	var ch agentopsv1alpha1.Channel
	if err := r.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: ref}, &ch); err != nil || ch.Spec.Adapter == "" {
		return
	}
	// Bounded like every chat step: a bus that accepts nothing must not hold
	// the reconcile that parks this conversation.
	nctx, cancel := context.WithTimeout(ctx, r.chatBudget())
	defer cancel()
	r.Ops.EnqueueMessage(nctx, &ch, conv, conv.ThreadFor(ref), chat.Notice(
		"⏳ Queued for capacity — every agent slot is busy. This starts as soon as one frees up."))
}

// setPhase moves an open conversation between open phases. The phase was
// decided from the record this pass read at its start, so the write re-decides
// against the LATEST record: a close that landed during the pass is kept,
// because Closed is sticky until an explicit reopen. Without that, the pass
// wrote Idle over Closed and left ClosedAt stamped, so the threads were never
// archived (TestConsoleLifecycle/close_then_delete).
func (r *ConversationReconciler) setPhase(ctx context.Context, conv *state.ConversationRecord, phase string) error {
	if conv.Phase == phase {
		return nil
	}
	return state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		if c.Phase != state.PhaseClosed {
			c.Phase = phase
		}
	})
}

// ensureTopics enqueues topic creation for every bound channel lacking a
// thread binding; reports whether any are still pending. Dangling channelRefs
// are skipped (that channel stays chat-less) without blocking the others.
func (r *ConversationReconciler) ensureTopics(ctx context.Context, conv *state.ConversationRecord) (bool, error) {
	pending := false
	var firstErr error
	for _, ref := range conv.ChannelRefs {
		existing := conv.ThreadFor(ref)
		archived := conv.ThreadArchived(ref)
		// A thread that exists and is not archived is a live thread: nothing to
		// do. A thread that exists and IS archived belongs to a conversation
		// that was closed and reopened, and needs re-establishing — carrying
		// its old id as a hint the adapter may honour or ignore.
		if existing != nil && !archived {
			continue
		}
		var ch agentopsv1alpha1.Channel
		if err := r.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: ref}, &ch); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if ch.Spec.Adapter == "" {
			continue
		}
		pending = true
		// async-command-bus design D-11: dispatch unconditionally, every pass.
		// The reconciler-level claim this used to gate on (durable-chat-ops-
		// broker's status.threads[].claim) is retired — OpQueue.EnqueueEnsureTopic
		// derives a stable per-conversation×channel CommandID (ops.go), and the
		// BUS dedups a resubmission while one is pending/running/retrying/
		// recently-succeeded. A second writer racing a claim write was the thing
		// the old placeholder guarded against; the bus's own dedup window makes
		// that guard redundant rather than merely harmless to skip.
		d := r.topicDescriptor(ctx, conv)
		if existing != nil {
			d.PreviousThreadID = *existing
		}
		r.Ops.EnqueueEnsureTopic(ctx, &ch, conv, d)
	}
	return pending, firstErr
}

// claimEnsureTopic, holdsLiveClaim and setClaim — the reconciler-level
// status.threads[].claim placeholder that used to gate dispatch above — are
// RETIRED (async-command-bus design D-11): OpQueue.EnqueueEnsureTopic's own
// stable per-conversation×channel CommandID is what the bus now dedups a
// resubmission against, so a second writer racing a claim write is no
// longer a thing dispatch here needs to guard against. A value still found
// in status.threads[].claim on upgrade (or written by a pre-upgrade
// replica) is never read for a decision again.

// topicDescriptor describes a conversation's thread for the adapter to NAME.
// The manager supplies facts — route, source, title, labels, lane — and no
// formatting: Telegram caps forum topics at 128 characters and takes no markup,
// a web chat has neither limit, and neither constraint belongs here.
func (r *ConversationReconciler) topicDescriptor(ctx context.Context, conv *state.ConversationRecord) chat.TopicDescriptor {
	d := chat.TopicDescriptor{
		Conversation: conv.Name,
		Title:        conv.Title,
		Pipeline:     r.inferredPipeline(ctx, conv),
	}
	// The FIRST input is what opened the conversation, so it names the lane and
	// the source the topic is about; later recurrences share both.
	if item := r.firstOriginatingInput(ctx, conv); item != nil {
		d.Source, d.Kind = item.Origin.Name, item.Origin.SignalKind
		if payload, ok := chat.InputPayload(ctx, r.Blobs, item); ok {
			d.Labels = payload.Labels
		}
	}
	return d
}

// firstOriginatingInput resolves the input that opened conv, the one
// topicDescriptor names the topic after — on the live path (design
// conversation-inputs-on-convoy-queues) nothing writes conv.Inputs any
// more, so that input is found on the bus instead: still queued
// (convinput.Waiting's own head-of-key read) or already claimed
// (conv.Inflight's own task uid, decoded the way chat.FanOutThread's
// inflightInputEntry does). conv.Inputs is tried last, as release N's own
// dual read — a record not yet reached by LegacyInputSweeper. Only an
// input carrying an Origin counts; one that predates provenance names no
// lane or source to show.
func (r *ConversationReconciler) firstOriginatingInput(ctx context.Context, conv *state.ConversationRecord) *state.InputItem {
	if item := firstOrigin(convinputWaitingItems(ctx, r.Bus, conv.Name)); item != nil {
		return item
	}
	if item := r.firstOriginatingInflightInput(ctx, conv); item != nil {
		return item
	}
	return firstOrigin(conv.Inputs) //nolint:staticcheck // the legacy record, tried last as release N's own dual read (D11)
}

// convinputWaitingItems is convinput.Waiting with a failed read folded into
// "nothing waiting" — the caller falls back to the next source either way.
func convinputWaitingItems(ctx context.Context, bus commandbus.Bus, conversation string) []state.InputItem {
	waiting, err := convinput.Waiting(ctx, bus, conversation)
	if err != nil {
		return nil
	}
	return waiting
}

// firstOriginatingInflightInput decodes conv.Inflight's claimed task the way
// chat.FanOutThread's inflightInputEntry does, returning its input only when
// it carries an Origin.
func (r *ConversationReconciler) firstOriginatingInflightInput(ctx context.Context, conv *state.ConversationRecord) *state.InputItem {
	if conv.Inflight == nil || conv.Inflight.TaskUID == "" || r.Bus == nil {
		return nil
	}
	task, err := r.Bus.GetTask(ctx, conv.Inflight.TaskUID)
	if err != nil {
		return nil
	}
	p, err := convinput.Decode(task.Payload)
	if err != nil || p.Item.Origin == nil {
		return nil
	}
	item := p.Item
	return &item
}

// firstOrigin returns the first item carrying an Origin, or nil — shared by
// every source firstOriginatingInput tries in turn.
func firstOrigin(items []state.InputItem) *state.InputItem {
	for i := range items {
		if items[i].Origin != nil {
			return &items[i]
		}
	}
	return nil
}

// inferredPipeline names the route that originated a conversation, or "" when
// the bindings are ambiguous. Conversations record no pipelineRef on purpose —
// this is the same inference /status and the console already use, and a blank
// answer is the honest one rather than a guess.
func (r *ConversationReconciler) inferredPipeline(ctx context.Context, conv *state.ConversationRecord) string {
	if p := chat.PipelineForConversation(ctx, r.Client, r.Namespaces.Control, conv); p != nil {
		return p.Name
	}
	return ""
}

// fanOutThread is the reconciler's call into the one thread fan-out point
// (chat.FanOutThread), plus the two pieces of bookkeeping only it owns: the
// DeliveryPending condition naming the channels still owed an answer, and the
// backfill of runs a pre-tracking manager wrote.
//
// Two facts keep it safe to run on EVERY reconcile:
//
//   - the op id is stable per conversation, input or run, and channel, so
//     re-enqueues dedup against the bus's pending and settled window, and the
//     CR's markers cover the window after a restart, when both are empty;
//   - a run written by a manager that did NOT track delivery is BACKFILLED as
//     delivered rather than sent (see RunStatus.DeliveryTracked). That is the
//     one migration hazard: without it, upgrading would re-post every recent
//     answer to every bound thread.
func (r *ConversationReconciler) fanOutThread(ctx context.Context, conv *state.ConversationRecord, runs []state.Run) {
	// Bus: without it, orderedEntries' own queue read (design conversation-
	// inputs-on-convoy-queues) sees nothing, and a chat input still sitting
	// on "in.conversation" — never dispatched yet — is never relayed to the
	// conversation's other bound channels at all.
	owed := chat.FanOutThread(ctx, chat.Env{Reader: r.Client, Blobs: r.Blobs, Conversations: r.Conversations, Namespace: r.Namespaces.Control, Bus: r.Bus}, r.Ops, conv, runs)
	if len(conv.ChannelRefs) == 0 || len(runs) == 0 {
		return
	}
	r.setDeliveryPendingCondition(ctx, conv, owed)
	var backfill []string
	for i := range runs {
		if !runs[i].DeliveryTracked {
			backfill = append(backfill, runs[i].RunID)
		}
	}
	if len(backfill) == 0 {
		return
	}
	if err := r.backfillDelivered(ctx, conv, backfill, runs); err != nil {
		log.FromContext(ctx).Error(err, "re-deriving undelivered run replies")
	}
}

// deliverMemberResults is the reconciler backstop for coordination-loop's
// "member's result becomes an input on its parent" rule: any run on THIS
// conversation not yet marked RoutedToParent gets appended again (idempotent
// per its dedup id) and marked once that succeeds.
func (r *ConversationReconciler) deliverMemberResults(ctx context.Context, conv *state.ConversationRecord,
	runs []state.Run) error {

	if conv.CausedBy == nil {
		return nil
	}
	var firstErr error
	for i := range runs {
		run := &runs[i]
		if run.RoutedToParent {
			continue
		}
		// Keyed on conv.ID, not conv.Name (conversation-identity Decision 6),
		// and must match internal/httpapi/server.go's fast-path dedup string
		// exactly — this is that same append's backstop, not a second event.
		dedup := "member:" + conv.ID + ":" + run.RunID
		if err := r.Router.AppendMemberResult(ctx, conv.CausedBy, conv.ID, conv.Name, dedup, run.Result); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := r.Runs.Grow(ctx, state.Key(conv.Name), run.RunID,
			state.Run{RoutedToParent: true}); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// setDeliveryPendingCondition names the channels still owed an answer.
//
// True carries the channel names, because "delivery is pending" without saying
// where is not actionable — one wedged transport among three bound channels
// looks identical to all three being down.
func (r *ConversationReconciler) setDeliveryPendingCondition(ctx context.Context,
	conv *state.ConversationRecord, owed map[string]bool) {

	cond := state.Condition{
		Type: ConditionDeliveryPending, Status: state.ConditionFalse,
		Reason: "AllDelivered", Message: "every recorded run has reached every bound thread",
	}
	if len(owed) > 0 {
		names := make([]string, 0, len(owed))
		for c := range owed {
			names = append(names, c)
		}
		sort.Strings(names) // stable: a condition that reshuffles reads as a change
		cond.Status = state.ConditionTrue
		cond.Reason = "Undelivered"
		cond.Message = "answers recorded but not yet posted to: " + strings.Join(names, ", ")
	}
	// Nothing to say about a conversation that has never produced an answer.
	if cond.Status == state.ConditionFalse && conv.FindCondition(ConditionDeliveryPending) == nil {
		return
	}
	// Unchanged writes nothing: Mutate does not spend a write per reconcile.
	if err := state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) { c.SetCondition(cond) }); err != nil {
		log.FromContext(ctx).Error(err, "patching DeliveryPending condition", "conversation", conv.Name)
	}
}

// backfillDelivered records pre-upgrade runs as delivered to every bound
// channel WITHOUT enqueueing anything. Their replies were posted by the manager
// that ran them; the markers simply did not exist yet.
func (r *ConversationReconciler) backfillDelivered(ctx context.Context, conv *state.ConversationRecord,
	runIDs []string, runs []state.Run) error {

	byID := map[string]*state.Run{}
	for i := range runs {
		byID[runs[i].RunID] = &runs[i]
	}
	for _, id := range runIDs {
		run := byID[id]
		if run == nil || run.DeliveryTracked {
			continue
		}
		// Tracked from here on, and already delivered as far as anyone can
		// tell — which is the honest record: this manager never owed it.
		err := r.Runs.Grow(ctx, state.Key(conv.Name), id, state.Run{
			DeliveryTracked: true, Delivered: conv.ChannelRefs,
		})
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return fmt.Errorf("backfilling delivery markers on %s: %w", conv.Name, err)
		}
	}
	return nil
}

// pruneProcessed removes queue entries dispatch has consumed, and deletes the
// out-of-line payload object with them. UNCHANGED, deliberately: pruning is
// what stops answered work from running twice, and that is all it was ever for.
//
// What changed is what it is allowed to be the last copy of. The RECORD is
// written into status.runs[].inputs by the same write that marks these ids
// processed (see httpapi.handleWorkDone), so by the time an id can appear in
// ProcessedInputIDs its message is already durable. That ordering is the
// guarantee this depends on, and it is one-directional: recording afterwards
// would let a crash in between destroy what somebody said, with the queue entry
// gone and nothing to re-read it from.
func (r *ConversationReconciler) pruneProcessed(ctx context.Context, conv *state.ConversationRecord) error {
	if len(conv.ProcessedInputIDs) == 0 {
		return nil
	}
	done := map[string]bool{}
	for _, id := range conv.ProcessedInputIDs {
		done[id] = true
	}
	var keep []state.InputItem
	var prune []state.InputItem
	for _, in := range conv.Inputs {
		if done[in.ID] {
			prune = append(prune, in)
		} else {
			keep = append(keep, in)
		}
	}
	if len(prune) == 0 {
		return nil
	}
	if err := state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		c.Inputs = slices.DeleteFunc(c.Inputs, func(in state.InputItem) bool { return done[in.ID] })
	}); err != nil {
		return err
	}
	for _, in := range prune {
		if in.PayloadRef != "" {
			if err := r.Blobs.Delete(ctx, in.PayloadRef); err != nil {
				return err
			}
		}
	}
	return nil
}

// evictIdleWorker evicts the longest-idle worker of pool p whose conversation
// has nothing queued — live is already scoped to p, so this can never evict a
// pod of the other pool (design D-3). It reports false when none can be
// evicted (every slot of this pool is held by a busy conversation) or the
// delete failed.
func (r *ConversationReconciler) evictIdleWorker(ctx context.Context, conv string, p pool, live []corev1.Pod) (types.UID, bool, error) {
	logger := log.FromContext(ctx)
	type cand struct {
		pod  corev1.Pod
		last time.Time
	}
	var cands []cand
	for i := range live {
		c, ok, err := r.conversationForPod(ctx, &live[i])
		if err != nil || !ok {
			continue
		}
		p := live[i]
		if !dispatch.NeedsWorker(&c) {
			last := c.CreatedAt
			if c.LastActivity != nil {
				last = *c.LastActivity
			}
			cands = append(cands, cand{p, last})
		}
	}
	if len(cands) == 0 {
		logger.Info("at the pool's active-conversation cap, all busy — pending",
			"conversation", conv, "pool", p, "cap", r.capFor(p))
		return "", false, nil
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].last.Before(cands[j].last) })
	logger.Info("evicting idle worker to make room", "pod", cands[0].pod.Name)
	if err := r.Delete(ctx, &cands[0].pod); err != nil && !apierrors.IsNotFound(err) {
		return "", false, err
	}
	return cands[0].pod.UID, true, nil
}

// createRuntimePod re-checks the conversation cap against a FRESH pod list —
// admission decided against a possibly stale cache, so this is the last word —
// and evicts an idle worker when that is what a slot costs. Returns
// created=false when every slot is held by a busy conversation.
func (r *ConversationReconciler) createRuntimePod(ctx context.Context, conv *state.ConversationRecord) (bool, error) {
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
	if err := r.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: conv.ProfileRef}, &profile); err != nil {
		return false, err
	}
	mcpRes, mcpCM, err := r.ensureMCPConfigMap(ctx, conv)
	if err != nil {
		// A binding that cannot resolve stays visible on the conversation and
		// the pod is not created with silently reduced capability.
		reason := "MCPResolutionFailed"
		var rawExclusive *mcpcompile.RawExclusiveError
		if errors.As(err, &rawExclusive) {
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
	resolved, err := runtimepod.ResolveFor(ctx, r.Client, r.Conversations, r.Namespaces.Control, conv, r.Runtime)
	if err != nil {
		return false, err
	}

	// Named from the CRs alone, no Secret or ConfigMap read (decision 5 of
	// split-conversation-namespace): what the pod about to be built will ask
	// the kubelet to resolve, in the conversations namespace.
	r.setExpectedReferencesCondition(ctx, conv, &profile, mcpRes, resolved.Config)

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
		resolved.Config.ContextPVC = ""
		resolved.ContextSync = nil
		logger.Info("starting a runtime pod WITHOUT its context volume; the conversation has lost its memory",
			"conversation", conv.Name, "failures", conv.RuntimeStartFailures)
	}

	pod := runtimepod.Build(conv, &profile, mcpRes, mcpCM, resolved, r.MasterToken)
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
		return false, err
	}
	created = true
	r.awaitVisible(ctx, conv.ID, release)
	// The pod exists; everything from here until the agent's first /work is
	// scheduling and boot, and used to be a silent gap in the sequence.
	r.Activity.Emit(activity.Event{
		Kind:         activity.KindRuntimeStarting,
		Status:       activity.StatusOK,
		Conversation: conv.Name,
		From:         &activity.NodeRef{Kind: activity.NodeConversation, Name: conv.Name},
		To:           &activity.NodeRef{Kind: activity.NodeRuntime, Name: pod.Name},
		Detail:       "runtime pod created" + degradedSuffix(degraded),
	})

	return true, state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		c.RuntimePod = pod.Name
		// What mediation actually covers, judged from the endpoints just compiled.
		// A conversation with one unenforceable endpoint is not mostly mediated, and
		// an operator who enabled the feature has every reason to think otherwise
		// unless told.
		applyMediationCondition(c, mediationCondition(mcpRes, resolved.EgressMediation))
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
	return cond != nil && cond.Reason == ReasonVolumeUnavailable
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
	conv *state.ConversationRecord) (mcpcompile.Result, string, error) {

	var (
		configs []agentopsv1alpha1.MCPConfigSpec
		names   []string
	)
	if binding := conv.MCPConfigs; binding != nil {
		for _, ref := range binding.Refs {
			var mc agentopsv1alpha1.MCPConfig
			if err := r.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: ref}, &mc); err != nil {
				return mcpcompile.Result{}, "", fmt.Errorf("bound MCPConfig %q: %w", ref, err)
			}
			configs = append(configs, mc.Spec)
			names = append(names, ref)
		}
	}
	res, err := mcpcompile.Compile(configs, names)
	if err != nil {
		return mcpcompile.Result{}, "", err
	}
	if res.JSON == "" { // raw ref is mounted directly
		return res, "", nil
	}
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name: convMCPConfigMapName(conv.Name), Namespace: r.Namespaces.Conversations,
	}}
	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, cm, func() error {
		cm.Data = map[string]string{"mcp.json": res.JSON}
		return r.own(conv, cm)
	})
	return res, cm.Name, err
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

// MapRuntimePodToPending maps a freed capacity slot to the conversations that
// might take it: the oldest Pending ones OF THE DELETED POD'S OWN POOL, up to
// that pool's own ceiling (separate-member-slot-pool design D-4) — a freed
// member slot wakes pending members, never a pending conversation, and vice
// versa.
//
// Owns(&corev1.Pod{}) cannot do this — it routes a pod event to the pod's OWN
// conversation, which is precisely the conversation that no longer needs the
// slot. Without this watch a freed slot waits on the 30 s requeue backstop.
func (r *ConversationReconciler) MapRuntimePodToPending(ctx context.Context, obj client.Object) []reconcile.Request {
	// The store is scoped to one namespace (design D-2), so a pod beside another
	// install's conversations has nothing to wake here.
	if obj != nil && obj.GetNamespace() != "" && obj.GetNamespace() != r.Namespaces.Conversations {
		return nil
	}
	p := poolConversations
	if obj != nil {
		p = r.poolOfID(ctx, obj.GetLabels()[runtimepod.LabelConversationID])
	}
	pending, err := r.Conversations.List(ctx, state.ByPhase, state.PhasePending)
	if err != nil {
		return nil
	}
	pending = slices.DeleteFunc(pending, func(c state.ConversationRecord) bool {
		return c.DeletionRequestedAt != nil || poolOf(c, nil) != p
	})
	sort.Slice(pending, func(i, j int) bool {
		if !pending[i].CreatedAt.Equal(pending[j].CreatedAt) {
			return pending[i].CreatedAt.Before(pending[j].CreatedAt)
		}
		return pending[i].Name < pending[j].Name
	})
	// One deletion frees one slot, but waking a few costs a no-op reconcile
	// each and covers the case where several exited at once. Each still makes
	// its own FIFO decision, so waking a younger one cannot let it jump ahead.
	n := r.capFor(p)
	if n < 1 {
		n = 1
	}
	if len(pending) > n {
		pending = pending[:n]
	}
	out := make([]reconcile.Request, 0, len(pending))
	for i := range pending {
		out = append(out, reconcile.Request{NamespacedName: types.NamespacedName{
			Namespace: r.Namespaces.Conversations, Name: pending[i].Name,
		}})
	}
	return out
}

// isRuntimePod: the watch above is about capacity, so only runtime pods count.
func isRuntimePod(obj client.Object) bool {
	return obj.GetLabels()[runtimepod.LabelApp] == runtimepod.LabelAppValue
}

// SetupWithManager wires the controller. The conversations themselves arrive on
// the store's feed (design D-6) rather than from an informer on the CRD; a
// runtime pod is still a Kubernetes object under every backend, so its events
// stay on the manager's cache.
//
// Owns(&corev1.Pod{}) is spelled out as a Watches on the pod with the owner
// read off its controller reference: the builder's Owns needs For(<the
// Conversation type>), which is the dependency this change removes.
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

func (r *ConversationReconciler) concurrency() int {
	if r.Concurrency > 0 {
		return r.Concurrency
	}
	return DefaultConversationConcurrency
}

func (r *ConversationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("conversation").
		WithOptions(controller.Options{MaxConcurrentReconciles: r.concurrency()}).
		WatchesRawSource(source.Func(r.startFeed)).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(r.mapPodToOwner)).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(r.MapRuntimePodToPending),
			builder.WithPredicates(predicate.Funcs{
				CreateFunc:  func(event.CreateEvent) bool { return false },
				UpdateFunc:  func(event.UpdateEvent) bool { return false },
				GenericFunc: func(event.GenericEvent) bool { return false },
				DeleteFunc:  func(e event.DeleteEvent) bool { return isRuntimePod(e.Object) },
			})).
		Complete(r)
}

// mapPodToOwner routes a pod event to the conversation that controls the pod,
// exactly what Owns(&corev1.Pod{}) did.
func (r *ConversationReconciler) mapPodToOwner(_ context.Context, obj client.Object) []reconcile.Request {
	ref := metav1.GetControllerOf(obj)
	if ref == nil || ref.Kind != conversationKind {
		return nil
	}
	gv, err := schema.ParseGroupVersion(ref.APIVersion)
	if err != nil || gv.Group != agentopsv1alpha1.GroupVersion.Group {
		return nil
	}
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: obj.GetNamespace(), Name: ref.Name}}}
}

// degradedSuffix names a pod started without its context volume, so the reason
// is on the hop rather than only in a condition.
func degradedSuffix(degraded bool) string {
	if degraded {
		return " WITHOUT its context volume (repeated storage failures)"
	}
	return ""
}

// startFailedEarly reports a pod that failed before its harness ever ran: it
// reached phase Failed, or an init container has exited non-zero and is being
// restarted in place (restartPolicy OnFailure keeps such a pod Pending).
func startFailedEarly(pod *corev1.Pod) bool {
	if pod.Status.Phase == corev1.PodFailed {
		return true
	}
	_, _, failed := initContainerFailure(pod)
	return failed
}

// podExited reports a runtime pod that is over: it Succeeded or Failed, or one
// of its containers is crash-looping. The last is what restartPolicy OnFailure
// changed — a container that keeps failing leaves the pod in phase Running, so
// the phase alone would keep a dead pod holding its slot for good.
func podExited(ctx context.Context, pod *corev1.Pod) bool {
	if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
		return true
	}
	name, detail, looping := crashLoopingContainer(pod)
	if looping {
		log.FromContext(ctx).Info("runtime pod's container keeps crashing, reaping the pod",
			"pod", pod.Name, "container", name, "evidence", detail)
	}
	return looping
}

// reapExitedPod deletes a runtime pod that is over and gives back the claim its
// run held.
func (r *ConversationReconciler) reapExitedPod(ctx context.Context, conv *state.ConversationRecord, pod *corev1.Pod) error {
	if err := r.Delete(ctx, pod); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete exited runtime pod %s: %w", pod.Name, err)
	}
	if conv.Inflight == nil && conv.RuntimePod == "" {
		return nil
	}
	// The claim this run held is failed AT ONCE, with no delay, BEFORE it is
	// cleared from the record (design conversation-inputs-on-convoy-queues,
	// D6): the pod is gone, so nothing will ever settle or renew it, and
	// leaving it merely held would strand the input for a whole lease before
	// the bus redelivers it on its own.
	if err := r.failVanishedRun(ctx, conv); err != nil {
		return err
	}
	return state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		c.Inflight = nil
		c.RuntimePod = ""
	})
}
