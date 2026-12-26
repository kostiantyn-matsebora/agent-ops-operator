package runtimepod

import (
	corev1 "k8s.io/api/core/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// Config is the resolved worker configuration (from a AgentRuntime CR merged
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
	// Command/Args override the image entrypoint (e.g. a stub worker script).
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
