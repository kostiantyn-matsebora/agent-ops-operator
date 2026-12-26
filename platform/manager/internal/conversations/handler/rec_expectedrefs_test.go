package handler

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	runtimescontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/contract"
	wiringhandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/handler"
)

func valueFromSecret(name string) *corev1.EnvVarSource {
	return &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: "token",
	}}
}

func valueFromConfigMap(name string) *corev1.EnvVarSource {
	return &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: "value",
	}}
}

// namedBy runs the references a conversation's specs hold through the wiring
// module's rule, as the reconciler's query does.
func namedBy(t *testing.T, profile *agentopsv1alpha1.AgentProfile, runtimeEnv []corev1.EnvVar,
	mcp runtimescontract.CompiledMCP) (string, bool) {
	t.Helper()
	backend := runtimescontract.Backend{}
	for _, r := range envRefs(runtimeEnv) {
		backend.EnvRefs = append(backend.EnvRefs, runtimescontract.EnvRef{Secret: r.Secret, ConfigMap: r.ConfigMap})
	}
	named, err := wiringhandler.Rules{}.ExpectedRefs(expectedRefsQuery("ns", profile, mcp, backend))
	if err != nil {
		t.Fatal(err)
	}
	return named.Message, named.Present
}

// TestExpectedReferencesNamesEveryReferenceKindWithNoRead pins
// split-conversation-namespace decision 5: every reference kind is derived
// from the CRs alone, with no Secret or ConfigMap object anywhere in reach of
// this function (it is never handed a client.Reader).
func TestExpectedReferencesNamesEveryReferenceKindWithNoRead(t *testing.T) {
	profile := &agentopsv1alpha1.AgentProfile{}
	profile.Spec.Repository = &agentopsv1alpha1.RepositorySpec{}
	profile.Spec.Repository.Auth = &agentopsv1alpha1.RepoAuth{
		Type:      agentopsv1alpha1.RepoAuthSSH,
		SecretRef: agentopsv1alpha1.ObjectRef{Name: "repo-key"},
	}
	profile.Spec.Env = []corev1.EnvVar{
		{Name: "PROFILE_TOKEN", ValueFrom: valueFromSecret("profile-secret")},
		{Name: "PROFILE_CFG", ValueFrom: valueFromConfigMap("profile-configmap")},
		{Name: "LITERAL", Value: "no-ref-here"},
	}
	runtimeEnv := []corev1.EnvVar{
		{Name: "MODEL_API_KEY", ValueFrom: valueFromSecret("model-credential")},
	}
	mcp := runtimescontract.CompiledMCP{
		EnvRefs:      []runtimescontract.EnvRef{{Secret: "mcp-secret"}},
		RawConfigMap: "raw-mcp-configmap",
	}

	message, ok := namedBy(t, profile, runtimeEnv, mcp)
	if !ok {
		t.Fatal("want the references named")
	}
	for _, want := range []string{"mcp-secret", "model-credential", "profile-secret", "repo-key",
		"profile-configmap", "raw-mcp-configmap"} {
		if !strings.Contains(message, want) {
			t.Errorf("message %q does not name %q", message, want)
		}
	}
	for _, absent := range []string{"no-ref-here", "LITERAL"} {
		if strings.Contains(message, absent) {
			t.Errorf("message %q names the literal %q", message, absent)
		}
	}
}

// TestExpectedReferencesRawSecretIsNamedAsASecret confirms mcp.RawSecret (a
// hand-written mcp.json mounted from a Secret rather than a ConfigMap) is
// named.
func TestExpectedReferencesRawSecretIsNamedAsASecret(t *testing.T) {
	message, ok := namedBy(t, &agentopsv1alpha1.AgentProfile{}, nil, runtimescontract.CompiledMCP{RawSecret: "raw-mcp-secret"})
	if !ok || !strings.Contains(message, "raw-mcp-secret") {
		t.Fatalf("message %q (named=%v) must name the raw Secret", message, ok)
	}
}

// TestExpectedReferencesNamesNothingForABareConversation mirrors
// setToolingCondition's own restraint: nothing to resolve, nothing to name.
func TestExpectedReferencesNamesNothingForABareConversation(t *testing.T) {
	if message, ok := namedBy(t, &agentopsv1alpha1.AgentProfile{}, nil, runtimescontract.CompiledMCP{}); ok {
		t.Fatalf("got %q, want nothing named", message)
	}
}
