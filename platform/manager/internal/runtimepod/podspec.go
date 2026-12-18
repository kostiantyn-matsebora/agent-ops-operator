// Package runtimepod builds the per-conversation runtime pod from a
// Conversation's own snapshot (execution identity, persistence claims, the
// resolved repository list — multi-repo-workspace design D2) plus its
// AgentProfile (env, resources), compiled MCP, credentials via valueFrom
// (the manager never touches secret material).
package runtimepod

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/mcpcompile"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// LabelApp marks runtime pods; LabelConversation binds one to its conversation.
// runtimeUID is the identity the agent container runs as.
//
// It was an inline literal, which was fine while nothing depended on it. Egress
// mediation does: interception tells the agent from the proxy by uid, so this
// value and egressProxyUID must stay distinct or the boundary is not one.
const runtimeUID int64 = 1000

// aopsMCPServerKey is the server key the chart's aops MCPConfig renders under
// (design D-F). AOPS_MCP_TOKEN is injected only when a conversation's bound
// MCPConfigs actually compiled this key — a Coordinator-rooted conversation
// whose capability never lists that toolset gets no token, since nothing
// would ever present it.
const aopsMCPServerKey = "aops"

const (
	LabelApp          = "app.kubernetes.io/name"
	LabelAppValue     = "agentops-runtime"
	LabelConversation = "agentops.dev/conversation"
	// LabelConversationID carries the conversation's ID, not its Name — a pod
	// of a reused name must still resolve to the conversation that created it
	// (design Decision 7, conversation-identity).
	LabelConversationID = "agentops.dev/conversation-id"
)

// Config is the resolved runtime-pod configuration (from a AgentRuntime CR merged
// over the manager's bootstrap defaults).
type Config struct {
	Image          string
	ServiceAccount string
	ControlURL     string
	IdleTTLMinutes int
	// ContextPVC (RWX) holds a conversation's durable accumulated context;
	// emptyDir when empty. The MOUNT PATH is the reference runtime's $HOME —
	// the volume is named for what it holds, the path for what the image needs.
	ContextPVC string
	// WorkspacePVC (RWX) backs the repository checkout, one subdirectory per
	// conversation; emptyDir when empty. Separate from ContextPVC because the
	// two are enabled independently — context by default, checkouts on request.
	WorkspacePVC string
	NodeSelector map[string]string
	// Command/Args override the image entrypoint (e.g. a stub harness script).
	Command []string
	Args    []string
	// Env: runtime-level extra environment.
	Env []corev1.EnvVar
	// DefaultResources when the profile doesn't override.
	DefaultResources *corev1.ResourceRequirements
	// ContextSyncImage is the sidecar that keeps context durable when a runtime
	// declares contextSync. Release-wide like the manager's own image, not a
	// per-runtime choice: it implements a contract, not a backend.
	ContextSyncImage string
	// EgressProxyImage is the proxy interposed in front of the agent when a
	// runtime declares egressMediation. Release-wide for the same reason
	// ContextSyncImage is: it implements a contract, not a backend.
	EgressProxyImage string
	// EgressInitImage installs the redirect at pod start. Separate from the
	// proxy image because it needs iptables and root and the proxy needs
	// neither, so keeping them apart keeps the privileged surface small.
	// Empty falls back to EgressProxyImage.
	EgressInitImage string
	// WorkspaceSyncImage is the init container that populates /workspace from
	// a conversation's own snapshotted repository list before the agent
	// starts (multi-repo-workspace design D4). Release-wide like the
	// manager's own image: it implements a contract, not a backend choice.
	// A real install always sets this alongside upgrading the manager
	// (design's own "Chart and manager rollout skew" risk calls a
	// half-upgraded install unsupported) — empty is treated the same
	// defensive way ContextSyncImage/EgressProxyImage's absence is: today's
	// pod, with no init container, rather than one the API server refuses
	// for an empty container image.
	WorkspaceSyncImage string
	// InputConsumerImage is the input-consumer container every runtime pod
	// carries beside its harness (conversation-inputs-on-convoy-queues D12): the
	// one container that claims, supervises, renews and reports a conversation's
	// inputs, the same image for every runtime. Release-wide like the other
	// sidecar images. Empty builds a pod without it, which no shipped install
	// does: main refuses to start without one.
	InputConsumerImage string
	// RunTimeoutMS is the input-consumer's per-run wall-clock limit, the
	// release-wide default. 0 leaves it to the consumer's own default. A
	// RUN_TIMEOUT_MS entry in the runtime's or the profile's env overrides it.
	RunTimeoutMS int
	// ContextLiveSizeLimit bounds the pod-local live context.
	//
	// In sidecar mode the WHOLE context tree is ephemeral — caches and tool state
	// included, which is the point — so this has to be generous enough for
	// them. Unbounded would let one runaway agent fill a node's disk; too small
	// evicts the pod mid-run. Empty leaves it unbounded, which is Kubernetes'
	// own default and the honest choice when an operator has not decided.
	ContextLiveSizeLimit string
}

// FromRuntime overlays a AgentRuntime spec on the bootstrap config.
func FromRuntime(rt *agentopsv1alpha1.AgentRuntimeSpec, fallback Config) Config {
	if rt == nil {
		return fallback
	}
	cfg := fallback
	cfg.Image = rt.Image
	cfg.Command = rt.Command
	cfg.Args = rt.Args
	cfg.Env = rt.Env
	if rt.ServiceAccountName != "" {
		cfg.ServiceAccount = rt.ServiceAccountName
	}
	if len(rt.NodeSelector) > 0 {
		cfg.NodeSelector = rt.NodeSelector
	}
	if rt.IdleTTLMinutes > 0 {
		cfg.IdleTTLMinutes = int(rt.IdleTTLMinutes)
	}
	// THE VOLUMES ARE NOT TOUCHED HERE, and that is the whole of the move: an
	// AgentRuntime declares neither, so a runtime overlay can no longer change
	// which claim a conversation mounts. The claims arrive on the CONVERSATION,
	// applied by ResolveFor above this.
	cfg.DefaultResources = rt.Resources
	return cfg
}

// PodName for a conversation.
func PodName(convName string) string { return "agentops-conv-" + convName }

// Resolved is the execution backend chosen for a profile: the pod config, plus
// the facts about it that callers other than the pod builder need.
type Resolved struct {
	Config Config
	// ContextStorage declares where the runtime keeps conversation context.
	// Empty when no AgentRuntime CR was found, i.e. the bootstrap fallback.
	ContextStorage agentopsv1alpha1.ContextStorage
	// ContextSync is the runtime's declaration of what to keep durable when the
	// live context lives on pod-local storage. Nil means today's behaviour: the
	// context volume mounted directly, no sidecar.
	ContextSync *agentopsv1alpha1.ContextSync
	// EgressMediation is the runtime's declaration that the agent's egress is
	// redirected through an enforcing proxy. Nil means today's pod: the agent
	// reaches whatever the network reaches.
	EgressMediation *agentopsv1alpha1.EgressMediation
	// ActingCoordinator is the Coordinator a MEMBER conversation acts for,
	// resolved by walking causedBy (design D-A, coordinator-owner-reach) —
	// "" for a conversation that is itself a Coordinator's own root (Build
	// reads conv.CoordinatorRef directly for that case) or that acts for
	// no Coordinator at all. See ResolveActingCoordinator's doc comment for
	// why this is a duplicated walk rather than an imported one.
	ActingCoordinator string
}

// ResolveFor picks the execution backend for a CONVERSATION and reports whether
// a named runtime was missing.
//
// ONE resolution rule, in one place: the reconciler builds pods from it and the
// dispatch path asks it whether continuity is possible here, and those two
// answering differently would mean a conversation promised continuity by one
// component and denied it by the other.
//
// IT TAKES THE CONVERSATION, NOT THE PROFILE, because the profile is no longer
// an input to the answer. Leaving one in the signature would leave a caller
// free to pass it and believe it mattered, which is the state this change ended.
// The deprecated profile ref is read INSIDE, off the conversation's own
// profileRef, for the one release it survives.
//
// PRECEDENCE, and no other order — see design D3:
//
//	runtime:  conversation.spec.runtimeRef -> profile.spec.runtimeRef
//	          (DEPRECATED) -> AgentRuntime/default -> bootstrap
//	identity: conversation.spec.serviceAccountName -> runtime.spec.serviceAccountName
//	          -> chart default (which reaches here as the bootstrap config)
//	storage:  conversation.spec.contextClaimName / .workspaceClaimName
//	          -> the release default (bootstrap config) -> ephemeral
//
// THE RUNTIME IS IN NO PART OF THE STORAGE CHAIN. It declares neither volume,
// so an overlay cannot move a conversation's claim, and there is nothing to
// heal from below the snapshot. Empty means ephemeral OR a conversation
// predating the field, and both resolve to the bootstrap default exactly as
// they always did.
//
// THE PIPELINE IS NOT IN EITHER CHAIN AT THIS POINT, and that is the guarantee
// rather than an omission: its fields were RESOLVED into the conversation at
// creation, so nothing reads a Pipeline at dispatch time and editing one cannot
// move a running conversation onto a different identity.
func ResolveFor(ctx context.Context, r client.Reader, store state.Collection[state.ConversationRecord], namespace string,
	conv *state.ConversationRecord, fallback Config) (Resolved, error) {

	name, explicit := runtimeNameFor(ctx, r, namespace, conv)
	// The conversation's snapshotted identity OVERRIDES the runtime's own, and
	// survives the runtime being missing entirely: a Pipeline naming an account
	// meant that account, whichever backend answers.
	//
	// The CLAIMS are applied on the same terms and for a stronger reason:
	// nothing else can supply them any more, so a missing runtime must not cost
	// a conversation the volume it has already written to.
	sa, ctxClaim, wsClaim := "", "", ""
	if conv != nil {
		sa = conv.ServiceAccountName
		ctxClaim, wsClaim = conv.ContextClaimName, conv.WorkspaceClaimName
	}
	// ActingCoordinator (design D-A, coordinator-owner-reach): resolved here,
	// once, regardless of which branch below answers — a MEMBER conversation
	// (no coordinatorRef of its own, like the self-heal reaper) still needs a
	// usable AOPS_MCP_TOKEN, and this is the only place in the pod-build path
	// with a Reader to walk causedBy with. Best-effort: a broken ancestry
	// chain must not fail an otherwise-ordinary pod build over a token this
	// conversation may not even use.
	actingCoordinator := ""
	if conv != nil {
		actingCoordinator = resolveActingCoordinatorBestEffort(ctx, store, conv)
	}
	applyStorage := func(cfg Config) Config {
		if ctxClaim != "" {
			cfg.ContextPVC = ctxClaim
		}
		if wsClaim != "" {
			cfg.WorkspacePVC = wsClaim
		}
		return cfg
	}
	var rt agentopsv1alpha1.AgentRuntime
	if err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &rt); err != nil {
		if explicit {
			return Resolved{}, err // a named runtime must exist
		}
		cfg := applyStorage(fallback)
		if sa != "" {
			cfg.ServiceAccount = sa
		}
		return Resolved{Config: cfg, ActingCoordinator: actingCoordinator}, nil
	}
	// A bad contextSync declaration fails HERE, where the error reaches the
	// Conversation's RuntimeStarted condition. Nothing writes AgentRuntime
	// status, so reporting it on that CR's readiness would mean inventing a
	// reconciler to hold one condition; the CRD schema already rejects the
	// structural errors at admission, and this catches what a schema cannot
	// express — a path that escapes the runtime's home directory.
	if err := rt.Spec.ContextSync.Validate(); err != nil {
		return Resolved{}, fmt.Errorf("runtime %q: %w", name, err)
	}
	cfg := applyStorage(FromRuntime(&rt.Spec, fallback))
	if sa != "" {
		cfg.ServiceAccount = sa
	}
	return Resolved{
		Config:            cfg,
		ContextStorage:    rt.Spec.ContextStorage,
		ContextSync:       rt.Spec.ContextSync,
		EgressMediation:   rt.Spec.EgressMediation,
		ActingCoordinator: actingCoordinator,
	}, nil
}

// runtimeNameFor is the runtime a conversation names, and whether it named one
// (a named runtime must exist, the default may be absent).
func runtimeNameFor(ctx context.Context, r client.Reader, namespace string, conv *state.ConversationRecord) (string, bool) {
	if conv == nil {
		return "default", false
	}
	if conv.RuntimeRef != "" {
		return conv.RuntimeRef, true
	}
	// DEPRECATED, one release: a profile applied before the upgrade keeps
	// dispatching to the runtime it named. Read below the conversation's
	// own snapshot — which already carries the Pipeline's choice — so an
	// install that adopts the new model needs no profile edit. Delete this
	// branch with AgentProfileSpec.RuntimeRef.
	if n := deprecatedProfileRuntime(ctx, r, namespace, conv); n != "" {
		return n, true
	}
	return "default", false
}

// deprecatedProfileRuntime reads AgentProfile.spec.runtimeRef off the
// conversation's profile. DELETE WITH THE FIELD — it is the whole of the
// one-release dual read, kept in one named function so its removal is one
// deletion rather than a sweep.
//
// A profile that cannot be read answers "" rather than failing: the caller then
// falls through to `default`, which is what a conversation with no snapshot and
// no readable profile ran on before this branch existed.
func deprecatedProfileRuntime(ctx context.Context, r client.Reader, namespace string,
	conv *state.ConversationRecord) string {

	if conv.ProfileRef == "" {
		return ""
	}
	var profile agentopsv1alpha1.AgentProfile
	if err := r.Get(ctx, types.NamespacedName{
		Namespace: namespace, Name: conv.ProfileRef}, &profile); err != nil {
		return ""
	}
	if profile.Spec.RuntimeRef == nil {
		return ""
	}
	return profile.Spec.RuntimeRef.Name
}

// ContinuityPossible reports whether a conversation on this backend can carry
// context between runs at all.
//
// A runtime keeping context on its context volume, in a deployment that provides
// none, can never continue anything: the pod exits on its idle timeout — a
// minute by default — and takes the context with it. Saying so BEFORE promising
// continuity is what separates a configuration the operator chose from a loss,
// and stops every follow-up failing for the former.
func (r Resolved) ContinuityPossible() bool {
	switch r.ContextStorage {
	case agentopsv1alpha1.ContextNone:
		return false
	case agentopsv1alpha1.ContextExternal:
		return true // stored somewhere the operator does not provide
	default:
		// `volume`, and the empty bootstrap case which is the reference runtime
		return r.Config.ContextPVC != ""
	}
}

// Build renders the runtime pod (namespace + ownerRef are set by the caller).
// mcpCM names the ConfigMap holding the compiled mcp.json — the shared
// profile-keyed one, or the conversation's own when its wiring binds MCPConfigs
// (raw refs in mcp override it).
func Build(conv *state.ConversationRecord, profile *agentopsv1alpha1.AgentProfile,
	mcp mcpcompile.Result, mcpCM string, resolved Resolved, masterToken string) *corev1.Pod {

	cfg := resolved.Config
	// SIDECAR MODE moves the live context onto pod-local storage and leaves the
	// durable volume to a separate container. It is opt-in per runtime: a
	// runtime that declares nothing gets exactly the pod it got before, which
	// is what lets an existing install upgrade without a migration.
	//
	// A DURABLE VOLUME IS THE THIRD CONDITION, on the same footing as the other
	// two rather than as an exception. There is nothing to snapshot to without
	// one, and the branch below mounts the claim by name — so an install
	// running without persistence would build a pod referencing a claim called
	// "", which is refused at admission. ContinuityPossible() already answers
	// "no volume, no promise" for exactly that case; failing here instead would
	// make the manager promise a fresh answer and then fail to provide one.
	sync := resolved.ContextSync
	sidecar := sync != nil && cfg.ContextSyncImage != "" && cfg.ContextPVC != ""

	// EGRESS MEDIATION redirects the agent's traffic through a proxy that
	// enforces the conversation's bound tool access. Opt-in per runtime on the
	// same terms as the sidecar above: a runtime declaring nothing gets exactly
	// the pod it got before.
	mediated := mediating(resolved)

	// The agent talks to the SIDECAR, which forwards to the manager. That
	// redirection is the whole mechanism: it is how work boundaries become
	// observable without the runtime image knowing anything about it.
	agentControlURL := cfg.ControlURL
	if sidecar {
		agentControlURL = "http://127.0.0.1:" + itoa(contextSyncPort)
	}

	// The repositories this conversation checks out are its OWN snapshot
	// (multi-repo-workspace design D2), never the profile read live above —
	// an edit to the profile after creation must change nothing a rebuilt
	// pod does. Cloning is no longer this container's business at all: the
	// workspace-sync init container built below populates /workspace from
	// exactly this snapshot, and the agent container is told only the fixed
	// mount point and, when one was resolved, the directory to start in —
	// never a URL, a ref or a credential (design D4/D5/D7). A conversation
	// with no repositories still gets WORKSPACE, pointing at an empty
	// directory, exactly as "no checkout" already did.
	env := []corev1.EnvVar{
		{Name: "ROLE", Value: "harness"},
		{Name: "CONVO_ID", Value: conv.ID},
		// The run API's loopback address. The input-consumer in the same pod
		// dials it, and nothing outside the pod can: the harness binds loopback
		// only and no Service or container port names it.
		{Name: "RUN_API_ADDR", Value: RunAPIAddr},
		{Name: "CONTROL_URL", Value: agentControlURL},
		// ALWAYS set, including the zero-repository case, so a runtime's
		// bootstrap code never has to branch on whether it is present
		// (design D7).
		{Name: "WORKSPACE", Value: workspaceMountPath},
		{Name: "HOME", Value: contextLiveMount},
		{Name: "MCP_CONFIG", Value: "/etc/agentops/mcp.json"},
		{Name: "POD_NAME", ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"},
		}},
	}
	// CONDITIONAL: a resolved workingDir only exists with two or more
	// repositories (design D7). Absent means the runtime starts in
	// WORKSPACE itself.
	if conv.WorkingDir != "" {
		env = append(env, corev1.EnvVar{Name: "START_DIR", Value: workspaceMountPath + "/" + conv.WorkingDir})
	}

	// AOPS_MCP_TOKEN (design D-F, widened by coordinator-owner-reach's design
	// D-A/D-D): derived here, never stored — the manager validates any
	// presented token by re-derivation, exactly as every other adapter token
	// in this manager is. Only a conversation whose wiring actually bound the
	// aops MCPConfig gets one; every other pod is unchanged.
	//
	// A Coordinator's own root names ITS coordinator directly. A MEMBER (no
	// coordinatorRef of its own — the self-heal reaper is the case this
	// exists for) falls back to resolved.ActingCoordinator, resolved by
	// ResolveFor walking causedBy to the uncaused root. Same token format
	// either way: `coordinator:<name>:<conversation>`, no new context.
	env = appendAopsToken(env, conv, mcp, resolved, masterToken)

	// workspace: the repository checkout, on a claim or ephemeral, mounted
	// at /workspace with NO migration (design D10) — every context stored
	// under the old /data/workspace path is stranded by the move, and an
	// operator upgrading deletes conversations first, as the chart's major
	// version and changelog say.
	//
	// The claim is mounted with a subPath rather than at a per-conversation
	// path so that one claim serves every conversation. The subPath is the
	// conversation's ID, not its Name: a name is unique only among LIVE
	// conversations, so a recreated name would otherwise mount the previous
	// conversation's tree (design Decision 1, conversation-identity). The
	// ID is new for every life of a name, which is what actually isolates
	// concurrent and successive runtime pods.
	var volumes []corev1.Volume
	workspaceMount := corev1.VolumeMount{Name: "workspace", MountPath: workspaceMountPath}
	if cfg.WorkspacePVC != "" {
		volumes = append(volumes, corev1.Volume{Name: "workspace", VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: cfg.WorkspacePVC},
		}})
		// subPath names WHOSE tree this mount reaches, so a sharing member
		// (member-shared-workspace design D2/D3) mounts the OWNER's subPath
		// instead of its own — the whole point of sharing is landing on the
		// same directory the owner already populated. WorkspaceOwnerID is
		// resolved ONCE, at creation (chat.createMember), exactly like
		// WorkspaceClaimName itself; it is never re-resolved here, so a later
		// edit to the causedBy chain cannot re-wire a running member onto a
		// different tree. Empty — every conversation that owns its own
		// workspace, which includes every conversation that predates this
		// field — keeps today's behaviour: its own ID.
		workspaceMount.SubPath = conv.ID
		if conv.WorkspaceOwnerID != "" {
			workspaceMount.SubPath = conv.WorkspaceOwnerID
		}
	} else {
		volumes = append(volumes, corev1.Volume{Name: "workspace",
			VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}})
	}
	mounts := []corev1.VolumeMount{workspaceMount}

	// context: the accumulated context (RWX PVC), pod-local under contextSync,
	// or ephemeral when no claim is configured at all. It is mounted at
	// /data/context, named for what it HOLDS, and $HOME is pointed at it.
	//
	// NOTHING INSIDE THE CONTEXT VOLUME MOVED. A claim's contents appear AT
	// the mount path, and $HOME stays /data/context regardless of where the
	// workspace checkout lives — the two are independent volumes.
	volumes = append(volumes, contextVolumes(cfg, sidecar)...)
	mounts = append(mounts, corev1.VolumeMount{Name: "context", MountPath: contextLiveMount})

	// NO repository auth reaches this container, or any container but
	// workspace-sync's own below (design D5) — removed along with
	// REPO_URL/REPO_REF/GIT_* rather than carried forward for a single
	// repository, since a credential one `env` away from an agent that can
	// run arbitrary commands is exactly the boundary this change exists to
	// close.

	// MCP: rendered ConfigMap (profile- or conversation-keyed) or raw ref
	switch {
	case mcp.RawConfigMap != "":
		mcpCM = mcp.RawConfigMap
	case mcp.RawSecret != "":
		volumes = append(volumes, corev1.Volume{Name: "mcp", VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{SecretName: mcp.RawSecret},
		}})
	}
	if mcp.RawSecret == "" {
		volumes = append(volumes, corev1.Volume{Name: "mcp", VolumeSource: corev1.VolumeSource{
			ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: mcpCM}},
		}})
	}
	mounts = append(mounts, corev1.VolumeMount{Name: "mcp", MountPath: "/etc/agentops", ReadOnly: true})

	env = append(env, cfg.Env...)
	env = append(env, mcp.Env...)
	env = append(env, profile.Spec.Env...)

	res := podResources(cfg, profile)

	uid := runtimeUID
	var initContainers []corev1.Container
	var gracePeriod *int64
	// WORKSPACE-SYNC FIRST: nothing else in this pod depends on the
	// checkout, but the agent's very first read of /workspace must see it
	// complete, so there is no reason to run it anywhere but first. Added
	// only when the snapshot resolved at least one repository — a
	// conversation with none gets no init container at all (spec's own "no
	// list, no init container" scenario).
	//
	// ALSO gated on an image being configured, same defensive posture as
	// EgressProxyImage/ContextSyncImage below: a real install ships the
	// image and the manager together (design's own "rollout skew" risk
	// calls a half-upgraded install unsupported), but an unconfigured image
	// must build TODAY'S pod rather than one the API server refuses outright
	// for an empty container image.
	//
	// A SHARING MEMBER gets none of this regardless of what its own
	// capability's repositories would otherwise have produced
	// (member-shared-workspace design D4): the owner has already run at
	// least one unit, so its tree is populated before any member exists, and
	// re-running the clone here would either touch a tree D6
	// (multi-repo-workspace) says is never touched again, or — worse — pull
	// in a different repository list and a different credential than the
	// tree the member is about to mount.
	if len(conv.Repositories) > 0 && cfg.WorkspaceSyncImage != "" && conv.WorkspaceOwnerID == "" {
		initContainers = append(initContainers, workspaceSyncContainer(conv, cfg, workspaceMount))
	}
	// ORDER MATTERS and is the fail-closed property: the redirect is installed
	// by an ordinary init container that RUNS TO COMPLETION, so it is in place
	// before any long-running container exists. Until the proxy answers, the
	// kernel refuses the redirected connections — there is no window in which
	// the agent reaches a mediated destination unmediated.
	if mediated {
		initContainers = append(initContainers,
			egressInitContainerSpec(cfg, resolved.EgressMediation))
	}
	if sidecar {
		initContainers = append(initContainers,
			contextSyncContainer(conv, cfg, sync, contextSyncMounts(conv)))
		g := contextSyncGrace
		gracePeriod = &g
	}
	if mediated {
		// The proxy always forwards to the destination the caller intended, so
		// this URL is not a forwarding target — it is how the proxy RECOGNISES
		// the work contract in the stream, which is where the access decision
		// arrives. It is the MANAGER's URL in both modes: with a sidecar the
		// agent talks to loopback and the sidecar talks to the manager, and it
		// is the sidecar's connection that carries the work unit.
		initContainers = append(initContainers, egressProxyContainerSpec(
			cfg, resolved.EgressMediation, mcpEndpoints(mcp.Endpoints), cfg.ControlURL))
	}

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: PodName(conv.Name),
			Labels: map[string]string{
				LabelApp:            LabelAppValue,
				LabelConversation:   conv.Name,
				LabelConversationID: conv.ID,
			},
		},
		Spec: corev1.PodSpec{
			ServiceAccountName: cfg.ServiceAccount,
			// OnFailure, never Never: a container that exits non-zero is
			// restarted in place and one that exits 0 is final. That is what
			// lets a killed input-consumer reattach to the run it holds
			// (inputconsumer.go) — under Never it left a Running pod with a dead
			// consumer for good. Exit 0 stays the idle shutdown's own signal.
			RestartPolicy:  corev1.RestartPolicyOnFailure,
			NodeSelector:   cfg.NodeSelector,
			InitContainers: initContainers,
			// A longer grace ONLY in sidecar mode: the final checkpoint runs on
			// SIGTERM, and a grace period that expires mid-copy turns every
			// clean shutdown into the lossy case.
			TerminationGracePeriodSeconds: gracePeriod,
			SecurityContext: &corev1.PodSecurityContext{
				RunAsUser: &uid, RunAsGroup: &uid, FSGroup: &uid,
			},
			Containers: []corev1.Container{{
				Name:         HarnessContainer,
				Image:        cfg.Image,
				Command:      cfg.Command,
				Args:         cfg.Args,
				Env:          env,
				Resources:    res,
				VolumeMounts: mounts,
			}},
			Volumes: volumes,
		},
	}
	if cfg.InputConsumerImage != "" {
		pod.Spec.Containers = append(pod.Spec.Containers,
			inputConsumerContainer(conv, cfg, agentControlURL, profile))
	}
	if mediated {
		for i := range pod.Spec.Containers {
			hardenAgentContainer(&pod.Spec.Containers[i])
		}
	}
	return pod
}

// appendAopsToken adds AOPS_MCP_TOKEN when the conversation acts for a
// Coordinator and its wiring bound the aops MCP server.
func appendAopsToken(env []corev1.EnvVar, conv *state.ConversationRecord, mcp mcpcompile.Result,
	resolved Resolved, masterToken string) []corev1.EnvVar {
	coordinatorName := resolved.ActingCoordinator
	if conv.CoordinatorRef != "" {
		coordinatorName = conv.CoordinatorRef
	}
	if coordinatorName == "" {
		return env
	}
	if _, bound := mcp.Endpoints[aopsMCPServerKey]; !bound {
		return env
	}
	return append(env, corev1.EnvVar{
		Name:  "AOPS_MCP_TOKEN",
		Value: DeriveCoordinatorToken(masterToken, coordinatorName, conv.Name),
	})
}

// podResources is the harness's resources: the built-in default, overridden by
// the runtime's, overridden by the profile's.
func podResources(cfg Config, profile *agentopsv1alpha1.AgentProfile) corev1.ResourceRequirements {
	res := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("256Mi")},
		Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("1536Mi")},
	}
	if cfg.DefaultResources != nil {
		res = *cfg.DefaultResources
	}
	if profile.Spec.Resources != nil {
		res = *profile.Spec.Resources
	}
	return res
}

// contextVolumes is the context volume(s): the accumulated context (RWX PVC),
// pod-local under contextSync, or ephemeral when no claim is configured at all.
func contextVolumes(cfg Config, sidecar bool) []corev1.Volume {
	switch {
	case sidecar:
		// The agent gets EPHEMERAL storage and no access to the durable volume
		// whatsoever. Two things follow, and both are wanted: a corrupt volume
		// can no longer stop a run that is already going, and an agent can no
		// longer read another conversation's context or write to the volume,
		// because it holds no mount of it.
		//
		// The durable claim, per conversation. The subPath applies ONLY here:
		// changing the layout for every install would be a migration, and this
		// way an install that has not opted in keeps its context exactly where
		// it already is.
		return []corev1.Volume{
			{Name: "context", VolumeSource: corev1.VolumeSource{EmptyDir: emptyDirWithLimit(cfg.ContextLiveSizeLimit)}},
			{Name: "context-store", VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: cfg.ContextPVC},
			}},
		}
	case cfg.ContextPVC != "":
		return []corev1.Volume{{Name: "context", VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: cfg.ContextPVC},
		}}}
	default:
		return []corev1.Volume{{Name: "context", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}}
	}
}

func itoa(i int) string {
	if i <= 0 {
		return "30"
	}
	s := ""
	for i > 0 {
		s = string(rune('0'+i%10)) + s
		i /= 10
	}
	return s
}
