// Package runtimepod builds the per-conversation runtime pod from a
// Conversation's own snapshot (execution identity, persistence claims, the
// resolved repository list — multi-repo-workspace design D2) plus its
// AgentProfile (env, resources), compiled MCP, credentials via valueFrom
// (the manager never touches secret material).
package runtimepod

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/mcpcompile"
)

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

// Volume, container and path names of the runtime pod, spelled once.
const (
	volumeMCP           = "mcp"
	volumeContextStore  = "context-store"
	workerContainerName = domain.WorkerContainerName
	workerRole          = "worker"
	mcpMountPath        = "/etc/agentops"
	mcpConfigPath       = mcpMountPath + "/mcp.json"
)

// contextMode is where a pod keeps the agent's live context.
type contextMode int

const (
	// contextDirect mounts the context volume straight into the agent.
	contextDirect contextMode = iota
	// contextSidecar keeps live context pod-local and snapshots it through
	// the context-sync sidecar.
	contextSidecar
)

// egressMode is whether the pod's outbound traffic passes the egress proxy.
type egressMode int

const (
	egressDirect egressMode = iota
	egressMediated
)

// Upper bounds on what Build assembles, so the slices are allocated once.
const (
	maxPodVolumes  = 4 // workspace, up to two context volumes, mcp
	maxAgentMounts = 3 // workspace, context, mcp
)

// podInputs is everything the pod's containers are built from, with the two
// modes resolved once so no builder re-derives them.
type podInputs struct {
	conv           *state.ConversationRecord
	profile        *agentopsv1alpha1.AgentProfile
	mcp            mcpcompile.Result
	resolved       Resolved
	masterToken    string
	contextStorage contextMode
	egress         egressMode
}

func newPodInputs(conv *state.ConversationRecord, profile *agentopsv1alpha1.AgentProfile,
	mcp mcpcompile.Result, resolved Resolved, masterToken string) podInputs {
	in := podInputs{conv: conv, profile: profile, mcp: mcp, resolved: resolved, masterToken: masterToken}
	in.contextStorage = contextDirect
	if usesContextSidecar(resolved) {
		in.contextStorage = contextSidecar
	}
	if mediating(resolved) {
		in.egress = egressMediated
	}
	return in
}

// Build renders the runtime pod (namespace + ownerRef are set by the caller).
// mcpCM names the ConfigMap holding the compiled mcp.json — the shared
// profile-keyed one, or the conversation's own when its wiring binds MCPConfigs
// (raw refs in mcp override it).
func Build(conv *state.ConversationRecord, profile *agentopsv1alpha1.AgentProfile,
	mcp mcpcompile.Result, mcpCM string, resolved Resolved, masterToken string) *corev1.Pod {

	cfg := resolved.Config
	in := newPodInputs(conv, profile, mcp, resolved, masterToken)

	workspaceVol, workspaceMounts := workspaceVolume(conv, cfg)
	volumes := make([]corev1.Volume, 0, maxPodVolumes)
	volumes = append(volumes, workspaceVol)
	// The context volume is mounted at /data/context, named for what it HOLDS,
	// and $HOME is pointed at it.
	volumes = append(volumes, contextVolumes(cfg, in.contextStorage)...)
	mounts := make([]corev1.VolumeMount, 0, maxAgentMounts+len(workspaceMounts))
	mounts = append(mounts, workspaceMounts...)
	mounts = append(mounts, corev1.VolumeMount{Name: string(kernel.VolumeContext), MountPath: contextLiveMount})

	// NO repository auth reaches this container, or any container but
	// workspace-sync's own (design D5): a credential one `env` away from an
	// agent that can run arbitrary commands is exactly the boundary the
	// workspace-sync split exists to close.
	mcpVol := mcpVolume(mcp, mcpCM)
	volumes = append(volumes, mcpVol...)
	mounts = append(mounts, corev1.VolumeMount{Name: volumeMCP, MountPath: mcpMountPath, ReadOnly: true})

	uid := runtimeUID
	var gracePeriod *int64
	if in.contextStorage == contextSidecar {
		// A longer grace ONLY in sidecar mode: the final checkpoint runs on
		// SIGTERM, and a grace period that expires mid-copy turns every
		// clean shutdown into the lossy case.
		g := contextSyncGrace
		gracePeriod = &g
	}

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: kernel.PodName(conv.Name),
			Labels: map[string]string{
				kernel.LabelApp:            kernel.LabelAppValue,
				kernel.LabelConversation:   conv.Name,
				kernel.LabelConversationID: conv.ID,
			},
		},
		Spec: corev1.PodSpec{
			ServiceAccountName: cfg.ServiceAccount,
			RestartPolicy:      corev1.RestartPolicyNever,
			NodeSelector:       cfg.NodeSelector,
			// workspace-sync only ever runs for a conversation resolving its OWN
			// tree (needsWorkspaceSync requires WorkspaceOwnerID == ""), which is
			// exactly the case workspaceMounts never splits into more than one —
			// the scoped shapes apply only to a sharing member.
			InitContainers:                initContainers(in, workspaceMounts[0]),
			TerminationGracePeriodSeconds: gracePeriod,
			SecurityContext: &corev1.PodSecurityContext{
				RunAsUser: &uid, RunAsGroup: &uid, FSGroup: &uid,
			},
			Containers: []corev1.Container{
				agentContainer(in, mounts),
			},
			Volumes: volumes,
		},
	}
	if in.egress == egressMediated {
		hardenAgentContainer(&pod.Spec.Containers[0])
	}
	return pod
}

// usesContextSidecar reports whether the runtime moves its live context onto
// pod-local storage and leaves the durable volume to a separate container.
// It is opt-in per runtime: a runtime that declares nothing gets exactly the
// pod it got before, which is what lets an existing install upgrade without a
// migration.
//
// A DURABLE VOLUME IS THE THIRD CONDITION, on the same footing as the other
// two rather than as an exception. There is nothing to snapshot to without
// one, and the pod would mount the claim by name — so an install running
// without persistence would reference a claim called "", which is refused at
// admission. ContinuityPossible() already answers "no volume, no promise".
func usesContextSidecar(resolved Resolved) bool {
	cfg := resolved.Config
	return resolved.ContextSync != nil && cfg.ContextSyncImage != "" && cfg.ContextPVC != ""
}

// agentContainer is the worker container: the agent's image, its environment
// and its mounts.
func agentContainer(in podInputs, mounts []corev1.VolumeMount) corev1.Container {
	cfg := in.resolved.Config
	return corev1.Container{
		Name:         workerContainerName,
		Image:        cfg.Image,
		Command:      cfg.Command,
		Args:         cfg.Args,
		Env:          agentEnv(in),
		Resources:    podResources(cfg, in.profile),
		VolumeMounts: mounts,
	}
}

// agentEnv is the worker's environment: the fixed contract variables, then
// the runtime's, the MCP compile's and the profile's own, later winning.
func agentEnv(in podInputs) []corev1.EnvVar {
	conv, cfg := in.conv, in.resolved.Config

	// The agent talks to the SIDECAR, which forwards to the manager. That
	// redirection is the whole mechanism: it is how work boundaries become
	// observable without the runtime image knowing anything about it.
	agentControlURL := cfg.ControlURL
	if in.contextStorage == contextSidecar {
		agentControlURL = "http://127.0.0.1:" + itoa(contextSyncPort)
	}

	// The repositories this conversation checks out are its OWN snapshot
	// (multi-repo-workspace design D2), never the profile read live. Cloning
	// is the workspace-sync init container's business: the agent container is
	// told only the fixed mount point and, when one was resolved, the
	// directory to start in — never a URL, a ref or a credential (D4/D5/D7).
	env := []corev1.EnvVar{
		{Name: "ROLE", Value: workerRole},
		{Name: "CONVO_ID", Value: conv.ID},
		{Name: "CONTROL_URL", Value: agentControlURL},
		// ALWAYS set, including the zero-repository case, so a runtime's
		// bootstrap code never has to branch on whether it is present
		// (design D7).
		{Name: "WORKSPACE", Value: workspaceMountPath},
		{Name: "RUNTIME_IDLE_TTL_M", Value: itoa(cfg.IdleTTLMinutes)},
		{Name: "HOME", Value: contextLiveMount},
		{Name: "MCP_CONFIG", Value: mcpConfigPath},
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
	// presented token by re-derivation. Only a conversation whose wiring bound
	// the aops MCPConfig gets one; every other pod is unchanged.
	env = appendAopsToken(env, conv, in.mcp, in.resolved, in.masterToken)

	env = append(env, cfg.Env...)
	env = append(env, in.mcp.Env...)
	return append(env, in.profile.Spec.Env...)
}

// workspaceVolume is the repository checkout volume and its mount(s), on a
// claim or ephemeral, at /workspace with NO migration (design D10).
//
// The claim is mounted with a subPath so one claim serves every
// conversation. The subPath is the conversation's ID, not its Name: a name
// is unique only among LIVE conversations, so a recreated name would
// otherwise mount the previous conversation's tree (conversation-identity
// design Decision 1).
//
// A sharing member scoped by `agents[].repos`/`subPath` (per-repo-scoping)
// gets MORE THAN ONE mount, or a narrower one, of the SAME claim — never a
// second volume — so the owner's un-selected repositories are never
// present in the pod at all, not merely hidden by convention.
func workspaceVolume(conv *state.ConversationRecord, cfg Config) (corev1.Volume, []corev1.VolumeMount) {
	name := string(kernel.VolumeWorkspace)
	if cfg.WorkspacePVC == "" {
		return corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
			[]corev1.VolumeMount{{Name: name, MountPath: workspaceMountPath}}
	}
	vol := corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{
		PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: cfg.WorkspacePVC},
	}}
	// subPath names WHOSE tree this mount reaches, so a sharing member
	// (member-shared-workspace design D2/D3) mounts the OWNER's subPath
	// instead of its own. WorkspaceOwnerID is resolved ONCE, at creation, and
	// never re-resolved here, so a later edit to the causedBy chain cannot
	// re-wire a running member onto a different tree. Empty keeps the
	// conversation's own ID.
	ownerSubPath := conv.ID
	if conv.WorkspaceOwnerID != "" {
		ownerSubPath = conv.WorkspaceOwnerID
	}
	return vol, workspaceMounts(name, ownerSubPath, conv)
}

// workspaceMounts is per-repo-scoping's own mount shape: with a `repos`
// selector, one mount per named repository, each a SIBLING subPath of the
// owner's tree at /workspace/<name> — the owner's other repositories never
// get a VolumeMount at all, which is what makes isolation hard rather than
// a path convention. With a `subPath` selector, one mount of that single
// sub-directory, still at /workspace. With neither, the owner's (or the
// conversation's own) whole subPath, exactly as before this change.
func workspaceMounts(volumeName, ownerSubPath string, conv *state.ConversationRecord) []corev1.VolumeMount {
	if len(conv.WorkspaceRepos) > 0 {
		mounts := make([]corev1.VolumeMount, len(conv.WorkspaceRepos))
		for i, repo := range conv.WorkspaceRepos {
			mounts[i] = corev1.VolumeMount{
				Name: volumeName, MountPath: workspaceMountPath + "/" + repo, SubPath: ownerSubPath + "/" + repo,
			}
		}
		return mounts
	}
	subPath := ownerSubPath
	if conv.WorkspaceSubPath != "" {
		subPath = ownerSubPath + "/" + conv.WorkspaceSubPath
	}
	return []corev1.VolumeMount{{Name: volumeName, MountPath: workspaceMountPath, SubPath: subPath}}
}

// mcpVolume is the volume carrying mcp.json: the rendered ConfigMap
// (profile- or conversation-keyed) or the raw Secret ref. A raw ConfigMap ref
// replaces the rendered one.
func mcpVolume(mcp mcpcompile.Result, mcpCM string) []corev1.Volume {
	if mcp.RawSecret != "" {
		return []corev1.Volume{{Name: volumeMCP, VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{SecretName: mcp.RawSecret},
		}}}
	}
	if mcp.RawConfigMap != "" {
		mcpCM = mcp.RawConfigMap
	}
	return []corev1.Volume{{Name: volumeMCP, VolumeSource: corev1.VolumeSource{
		ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: mcpCM}},
	}}}
}

// initContainers are the pod's init and sidecar containers, in the order that
// is the fail-closed property: workspace-sync first, then the egress redirect
// (an ordinary init container that RUNS TO COMPLETION, so no window exists in
// which the agent reaches a mediated destination unmediated), then the context
// sidecar and the egress proxy.
func initContainers(in podInputs, workspaceMount corev1.VolumeMount) []corev1.Container {
	conv, cfg, resolved := in.conv, in.resolved.Config, in.resolved
	var out []corev1.Container
	if needsWorkspaceSync(conv, cfg) {
		out = append(out, workspaceSyncContainer(conv, cfg, workspaceMount))
	}
	if in.egress == egressMediated {
		out = append(out, egressInitContainerSpec(cfg, resolved.EgressMediation))
	}
	if in.contextStorage == contextSidecar {
		out = append(out, contextSyncContainer(conv, cfg, resolved.ContextSync, contextSyncMounts(conv)))
	}
	if in.egress == egressMediated {
		// The proxy always forwards to the destination the caller intended, so
		// this URL is not a forwarding target — it is how the proxy RECOGNISES
		// the work contract in the stream. It is the MANAGER's URL in both
		// modes: with a sidecar the sidecar's connection carries the work unit.
		out = append(out, egressProxyContainerSpec(
			cfg, resolved.EgressMediation, domain.MCPEndpoints(in.mcp.Endpoints), cfg.ControlURL))
	}
	return out
}

// needsWorkspaceSync reports whether the pod clones a checkout: only when the
// snapshot resolved at least one repository and an image is configured (an
// unconfigured image must build TODAY'S pod, not one the API server refuses).
// A SHARING MEMBER gets none (member-shared-workspace design D4): the owner's
// tree is already populated, and re-running the clone could pull a different
// repository list and credential than the tree the member mounts.
func needsWorkspaceSync(conv *state.ConversationRecord, cfg Config) bool {
	return len(conv.Repositories) > 0 && cfg.WorkspaceSyncImage != "" && conv.WorkspaceOwnerID == ""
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
		Value: domain.DeriveCoordinatorToken(masterToken, coordinatorName, conv.Name),
	})
}

// podResources is the worker's resources: the built-in default, overridden by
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
func contextVolumes(cfg Config, storage contextMode) []corev1.Volume {
	switch {
	case storage == contextSidecar:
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
			{Name: string(kernel.VolumeContext), VolumeSource: corev1.VolumeSource{EmptyDir: emptyDirWithLimit(cfg.ContextLiveSizeLimit)}},
			{Name: volumeContextStore, VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: cfg.ContextPVC},
			}},
		}
	case cfg.ContextPVC != "":
		return []corev1.Volume{{Name: string(kernel.VolumeContext), VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: cfg.ContextPVC},
		}}}
	default:
		return []corev1.Volume{{Name: string(kernel.VolumeContext), VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}}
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
