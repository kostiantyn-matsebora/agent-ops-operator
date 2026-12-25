package controller

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/mcpcompile"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/runtimepod"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/domain/expectedrefs"
)

// ConditionExpectedReferences and ReasonReferencesNamed are the condition the
// wiring module's expectedrefs rule defines (split-conversation-namespace
// decision 5), set here on a conversation.
const (
	ConditionExpectedReferences = expectedrefs.Condition
	ReasonReferencesNamed       = expectedrefs.ReasonNamed
)

// expectedReferences reads the CRs a conversation's pod resolves into the
// plain data the rule takes, and asks it. Reading a CR is this package's;
// what the references ARE is wiring/domain/expectedrefs'.
func expectedReferences(profile *agentopsv1alpha1.AgentProfile, runtimeEnv []corev1.EnvVar, mcp mcpcompile.Result) (secrets, configMaps []string) {
	src := expectedrefs.Sources{
		Env:          [][]expectedrefs.EnvRef{envRefs(profile.Spec.Env), envRefs(runtimeEnv), envRefs(mcp.Env)},
		RawConfigMap: mcp.RawConfigMap,
		RawSecret:    mcp.RawSecret,
	}
	//nolint:staticcheck // the single-repository shorthand stays supported indefinitely, and its auth names a Secret
	if repo := profile.Spec.Repository; repo != nil && repo.Auth != nil {
		src.RepoAuthSecret = repo.Auth.SecretRef.Name
	}
	return expectedrefs.Collect(src)
}

// envRefs is what each env var's valueFrom names.
func envRefs(envVars []corev1.EnvVar) []expectedrefs.EnvRef {
	out := make([]expectedrefs.EnvRef, 0, len(envVars))
	for _, e := range envVars {
		if e.ValueFrom == nil {
			continue
		}
		var ref expectedrefs.EnvRef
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

// setExpectedReferencesCondition derives the expected references and writes
// ConditionExpectedReferences, naming the conversations namespace they are
// expected in. A conversation with nothing to resolve gets no condition.
func (r *ConversationReconciler) setExpectedReferencesCondition(ctx context.Context, conv *state.ConversationRecord,
	profile *agentopsv1alpha1.AgentProfile, mcpRes mcpcompile.Result, runtime runtimepod.Config) {

	secrets, configMaps := expectedReferences(profile, runtime.Env, mcpRes)
	message, ok := expectedrefs.Message(r.Namespaces.Conversations, secrets, configMaps)
	if !ok {
		return
	}
	err := state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		c.SetCondition(state.Condition{
			Type: ConditionExpectedReferences, Status: state.ConditionTrue,
			Reason: ReasonReferencesNamed, Message: message,
		})
	})
	if err != nil {
		log.FromContext(ctx).Error(err, "patching ExpectedReferences condition", "conversation", conv.Name)
	}
}
