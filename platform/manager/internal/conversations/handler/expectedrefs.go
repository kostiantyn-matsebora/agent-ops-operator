package handler

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	runtimescontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/contract"
	wiringcontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
)

// ConditionExpectedReferences and ReasonReferencesNamed are the condition the
// wiring module's expected-references rule defines (split-conversation-namespace
// decision 5), set here on a conversation.
const (
	ConditionExpectedReferences = wiringcontract.ConditionExpectedReferences
	ReasonReferencesNamed       = wiringcontract.ReasonReferencesNamed
)

// expectedRefsQuery reads the CRs a conversation's pod resolves into the plain
// data the rule takes. Reading a CR is this package's; what the references ARE
// is wiring's.
func expectedRefsQuery(namespace string, profile *agentopsv1alpha1.AgentProfile,
	mcp runtimescontract.CompiledMCP, backend runtimescontract.Backend) wiringcontract.ExpectedRefs {

	q := wiringcontract.ExpectedRefs{
		ConversationsNamespace: namespace,
		Env: [][]wiringcontract.EnvRef{
			envRefs(profile.Spec.Env), runtimeRefs(backend.EnvRefs), runtimeRefs(mcp.EnvRefs),
		},
		RawConfigMap: mcp.RawConfigMap,
		RawSecret:    mcp.RawSecret,
	}
	//nolint:staticcheck // the single-repository shorthand stays supported indefinitely, and its auth names a Secret
	if repo := profile.Spec.Repository; repo != nil && repo.Auth != nil {
		q.RepoAuthSecret = repo.Auth.SecretRef.Name
	}
	return q
}

// runtimeRefs is what the runtimes module reported its environment names.
func runtimeRefs(refs []runtimescontract.EnvRef) []wiringcontract.EnvRef {
	out := make([]wiringcontract.EnvRef, 0, len(refs))
	for _, r := range refs {
		out = append(out, wiringcontract.EnvRef{Secret: r.Secret, ConfigMap: r.ConfigMap})
	}
	return out
}

// envRefs is what each env var's valueFrom names.
func envRefs(envVars []corev1.EnvVar) []wiringcontract.EnvRef {
	out := make([]wiringcontract.EnvRef, 0, len(envVars))
	for _, e := range envVars {
		if e.ValueFrom == nil {
			continue
		}
		var ref wiringcontract.EnvRef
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
	profile *agentopsv1alpha1.AgentProfile, mcp runtimescontract.CompiledMCP, backend runtimescontract.Backend) {

	named, err := r.peers().ExpectedRefs(ctx, expectedRefsQuery(r.Namespaces.Conversations, profile, mcp, backend))
	if err != nil {
		log.FromContext(ctx).Error(err, "naming the expected references", "conversation", conv.Name)
		return
	}
	if !named.Present {
		return
	}
	err = state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		c.SetCondition(state.Condition{
			Type: ConditionExpectedReferences, Status: state.ConditionTrue,
			Reason: ReasonReferencesNamed, Message: named.Message,
		})
	})
	if err != nil {
		log.FromContext(ctx).Error(err, "patching ExpectedReferences condition", "conversation", conv.Name)
	}
}
