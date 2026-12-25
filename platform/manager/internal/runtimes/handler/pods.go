// Package handler holds the runtimes module's handlers: the pod builder and
// MCP compiler (subpackages runtimepod and mcpcompile, which construct
// Kubernetes objects), the runtime start, egress-mediation, drain-awareness and
// workspace-layout rules read off cluster objects, and the three queries the
// module answers. The rules themselves are domain's.
package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/mcpcompile"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/runtimepod"
)

// Pods answers the module's queries: it resolves a conversation's execution
// backend, snapshots a capability's execution wiring and builds the runtime pod.
// It is stateless: everything it reads is read per call, which is per pod
// provisioning and never per request.
type Pods struct {
	// Reader reads the AgentRuntime, AgentProfile and MCPConfig CRs.
	Reader client.Reader
	// Conversations is read-only here: the module owns no record, it builds pods
	// for conversations.
	Conversations state.Collection[state.ConversationRecord]
	// Namespace is the control namespace, where the wiring and identity CRs live.
	Namespace string
	// Runtime is the release's bootstrap configuration, the floor every
	// resolution falls back to.
	Runtime runtimepod.Config
	// MasterToken derives the token a Coordinator's conversation presents.
	MasterToken string
}

// Resolve answers which execution backend a conversation runs on.
func (p *Pods) Resolve(q contract.ResolveRuntime) (contract.Backend, error) {
	ctx := context.Background()
	conv, err := p.conversation(ctx, q.ConversationID)
	if err != nil {
		return contract.Backend{}, err
	}
	resolved, err := runtimepod.ResolveFor(ctx, p.Reader, p.Conversations, p.Namespace, conv, p.Runtime)
	if err != nil {
		return contract.Backend{}, refuseRead(fmt.Sprintf("resolve the runtime of conversation %q", q.ConversationID), err)
	}
	return backendOf(resolved), nil
}

// Snapshot resolves a capability's execution wiring into what a new
// conversation freezes (runtimepod.SnapshotFor).
func (p *Pods) Snapshot(q contract.SnapshotExecution) (contract.ExecutionSnapshot, error) {
	spec := agentopsv1alpha1.AgentCapabilitySpec{
		ServiceAccountName: q.ServiceAccountName,
		Persistence:        persistenceOf(q.Context, q.Workspace),
	}
	if q.RuntimeRef != "" {
		spec.RuntimeRef = &agentopsv1alpha1.ObjectRef{Name: q.RuntimeRef}
	}
	if q.ProfileName != "" {
		spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: q.ProfileName}
	}
	snap := runtimepod.SnapshotFor(context.Background(), p.Reader, p.Namespace, q.Pipeline, spec, p.Runtime)
	return contract.ExecutionSnapshot{
		RuntimeRef:         snap.RuntimeRef,
		ServiceAccountName: snap.ServiceAccountName,
		ContextClaim:       snap.ContextClaimName,
		WorkspaceClaim:     snap.WorkspaceClaimName,
	}, nil
}

// Build renders the runtime pod of a conversation. The pod carries neither a
// namespace nor an owner: both are the caller's.
func (p *Pods) Build(q contract.BuildPod) (contract.PodBuilt, error) {
	ctx := context.Background()
	conv, err := p.conversation(ctx, q.ConversationID)
	if err != nil {
		return contract.PodBuilt{}, err
	}
	var profile agentopsv1alpha1.AgentProfile
	if getErr := p.Reader.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: conv.ProfileRef}, &profile); getErr != nil {
		return contract.PodBuilt{}, refuseRead(fmt.Sprintf("read profile %q", conv.ProfileRef), getErr)
	}
	mcp, compileErr := CompileBound(ctx, p.Reader, p.Namespace, conv.MCPConfigs)
	if compileErr != nil {
		return contract.PodBuilt{}, kernel.RefuseWrapped(kernel.CodePreconditionFailed, "compile the bound MCP configs", compileErr)
	}
	resolved, err := runtimepod.ResolveFor(ctx, p.Reader, p.Conversations, p.Namespace, conv, p.Runtime)
	if err != nil {
		return contract.PodBuilt{}, refuseRead(fmt.Sprintf("resolve the runtime of conversation %q", q.ConversationID), err)
	}
	if q.ContextLost {
		resolved.Config.ContextPVC = ""
		resolved.ContextSync = nil
	}
	pod := runtimepod.Build(conv, &profile, mcp, q.MCPConfigMap, resolved, p.MasterToken)
	manifest, err := json.Marshal(pod)
	if err != nil {
		return contract.PodBuilt{}, kernel.RefuseWrapped(kernel.CodeInternal, "serialize the pod", err)
	}
	built := contract.PodBuilt{Manifest: manifest, Name: pod.Name, Backend: backendOf(resolved)}
	if cond := MediationCondition(mcp, resolved.EgressMediation); cond != nil {
		built.Mediation = &contract.Mediation{
			Enforced: cond.Status == "True", Reason: cond.Reason, Message: cond.Message,
		}
	}
	return built, nil
}

// CompileBound reads the MCPConfigs a conversation's wiring bound and compiles
// them into one mcp.json, in ref order. No binding compiles to an empty
// document. A raw config bound beside another is *mcpcompile.RawExclusiveError.
func CompileBound(ctx context.Context, r client.Reader, namespace string,
	binding *state.ToolingBinding) (mcpcompile.Result, error) {

	var (
		configs []agentopsv1alpha1.MCPConfigSpec
		names   []string
	)
	if binding != nil {
		for _, ref := range binding.Refs {
			var mc agentopsv1alpha1.MCPConfig
			if err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ref}, &mc); err != nil {
				return mcpcompile.Result{}, fmt.Errorf("bound MCPConfig %q: %w", ref, err)
			}
			configs = append(configs, mc.Spec)
			names = append(names, ref)
		}
	}
	return mcpcompile.Compile(configs, names)
}

func (p *Pods) conversation(ctx context.Context, id string) (*state.ConversationRecord, error) {
	if id == "" {
		return nil, kernel.Refuse(kernel.CodeInvalidCommand, "a conversation ID is required")
	}
	conv, err := state.ConversationByID(ctx, p.Conversations, id)
	if errors.Is(err, state.ErrNotFound) {
		return nil, kernel.RefuseWrapped(kernel.CodeNotFound, fmt.Sprintf("no live conversation %q", id), err)
	}
	if err != nil {
		return nil, kernel.RefuseWrapped(kernel.CodeUnavailable, fmt.Sprintf("read conversation %q", id), err)
	}
	return conv, nil
}

// refuseRead is a refusal for a failed read: a named object that is not there
// is not found, anything else is the store being unreachable.
func refuseRead(what string, err error) error {
	if apierrors.IsNotFound(err) {
		return kernel.RefuseWrapped(kernel.CodeNotFound, what, err)
	}
	return kernel.RefuseWrapped(kernel.CodeUnavailable, what, err)
}

func backendOf(r runtimepod.Resolved) contract.Backend {
	cfg := r.Config
	return contract.Backend{
		EnvRefs: envRefsOf(cfg.Env),
		Image:   cfg.Image, ServiceAccount: cfg.ServiceAccount, ControlURL: cfg.ControlURL,
		IdleTTLMinutes: cfg.IdleTTLMinutes, ContextClaim: cfg.ContextPVC, WorkspaceClaim: cfg.WorkspacePVC,
		ContextStorage: string(r.ContextStorage), ContinuityPossible: r.ContinuityPossible(),
		ContextSync: r.ContextSync != nil, EgressMediation: r.EgressMediation != nil,
		ActingCoordinator: r.ActingCoordinator,
	}
}

func persistenceOf(ctxB, wsB *contract.PersistenceBinding) *agentopsv1alpha1.PipelinePersistence {
	if ctxB == nil && wsB == nil {
		return nil
	}
	return &agentopsv1alpha1.PipelinePersistence{Context: bindingOf(ctxB), Workspace: bindingOf(wsB)}
}

func bindingOf(b *contract.PersistenceBinding) *agentopsv1alpha1.PersistenceBinding {
	if b == nil {
		return nil
	}
	return &agentopsv1alpha1.PersistenceBinding{ClaimName: b.ClaimName, VolumeName: b.VolumeName}
}

// Compile compiles the MCPConfigs a conversation's wiring bound. A binding the
// compiler refuses (a raw config beside others) is an answer, not a failure of
// the read: the caller shows it on the conversation.
func (p *Pods) Compile(q contract.CompileBound) (contract.CompiledMCP, error) {
	var binding *state.ToolingBinding
	if q.MCPConfigs != nil {
		binding = &state.ToolingBinding{Refs: q.MCPConfigs}
	}
	res, err := CompileBound(context.Background(), p.Reader, p.Namespace, binding)
	if err != nil {
		var raw *mcpcompile.RawExclusiveError
		if errors.As(err, &raw) {
			return contract.CompiledMCP{Conflict: contract.ConflictRawNotExclusive, Message: err.Error()}, nil
		}
		return contract.CompiledMCP{}, kernel.RefuseWrapped(kernel.CodePreconditionFailed, err.Error(), err)
	}
	return contract.CompiledMCP{
		JSON: res.JSON, EnvRefs: envRefsOf(res.Env), RawConfigMap: res.RawConfigMap, RawSecret: res.RawSecret,
	}, nil
}

// envRefsOf reads what each variable's valueFrom names.
func envRefsOf(env []corev1.EnvVar) []contract.EnvRef {
	var out []contract.EnvRef
	for _, e := range env {
		if e.ValueFrom == nil {
			continue
		}
		var ref contract.EnvRef
		if s := e.ValueFrom.SecretKeyRef; s != nil {
			ref.Secret = s.Name
		}
		if c := e.ValueFrom.ConfigMapKeyRef; c != nil {
			ref.ConfigMap = c.Name
		}
		out = append(out, ref)
	}
	return out
}

// Classify reads a runtime pod's own status: whether it started, whether it is
// overdue, whether its agent container ever ran, and why it has not started.
func (p *Pods) Classify(q contract.ClassifyPod) (contract.PodClassification, error) {
	var pod corev1.Pod
	if err := json.Unmarshal(q.Pod, &pod); err != nil {
		return contract.PodClassification{}, kernel.RefuseWrapped(kernel.CodeInvalidCommand, "decode the pod", err)
	}
	fail := ClassifyStuckPod(&pod)
	return contract.PodClassification{
		Started:       PodStarted(&pod),
		Overdue:       RuntimeStartOverdue(&pod, q.Deadline, q.Now),
		WorkerEverRan: WorkerEverRan(&pod),
		Failure:       contract.StartFailure{Reason: fail.Reason, Message: fail.Message, Storage: fail.Storage},
	}, nil
}

// Backoff answers how long a conversation waits after consecutive start
// failures.
func (p *Pods) Backoff(q contract.StartBackoff) (contract.StartBackoffWait, error) {
	return contract.StartBackoffWait{Wait: domain.StartBackoff(q.Failures)}, nil
}
