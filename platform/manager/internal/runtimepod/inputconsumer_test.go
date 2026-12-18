package runtimepod

import (
	"testing"

	corev1 "k8s.io/api/core/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/mcpcompile"
)

func consumerCfg() Config {
	cfg := syncCfg()
	cfg.InputConsumerImage = "input-consumer:1"
	cfg.IdleTTLMinutes = 7
	return cfg
}

func envEntry(c *corev1.Container, name string) (corev1.EnvVar, bool) {
	for _, e := range c.Env {
		if e.Name == name {
			return e, true
		}
	}
	return corev1.EnvVar{}, false
}

// The pod carries a harness and an input-consumer, and no container is named
// for the retired word.
func TestPodCarriesHarnessAndInputConsumer(t *testing.T) {
	pod := build("c1", consumerCfg())
	names := map[string]bool{}
	for _, c := range pod.Spec.Containers {
		names[c.Name] = true
	}
	if !names["harness"] || !names["input-consumer"] || names["worker"] || len(names) != 2 {
		t.Fatalf("containers = %v, want exactly harness and input-consumer", names)
	}
	if pod.Spec.Containers[0].Name != "harness" {
		t.Fatalf("the harness stays the first container, got %q", pod.Spec.Containers[0].Name)
	}
	if got := container(pod, "input-consumer").Image; got != "input-consumer:1" {
		t.Fatalf("input-consumer image = %q", got)
	}
	if role := envOf(container(pod, "harness"), "ROLE"); role != "harness" {
		t.Fatalf("ROLE = %q, want harness", role)
	}
}

// An unset image builds the harness alone, the same defensive rule every other
// release-wide image follows (main refuses to start without it).
func TestNoInputConsumerImageBuildsNoConsumer(t *testing.T) {
	pod := build("c1", syncCfg())
	if container(pod, "input-consumer") != nil {
		t.Fatal("no image configured, no container")
	}
}

// The env split: the loop's knobs live on the consumer, the run API address on
// both, and nothing of the runtime's own env (credentials) reaches the consumer.
func TestInputConsumerEnv(t *testing.T) {
	cfg := consumerCfg()
	cfg.Env = []corev1.EnvVar{{Name: "PROVIDER_KEY", Value: "secret"}}
	pod := build("c1", cfg)
	ic, h := container(pod, "input-consumer"), container(pod, "harness")

	if got := envOf(ic, "CONTROL_URL"); got != "http://manager:8080" {
		t.Fatalf("CONTROL_URL = %q", got)
	}
	if got := envOf(ic, "CONVO_ID"); got == "" || got != envOf(h, "CONVO_ID") {
		t.Fatalf("CONVO_ID = %q", got)
	}
	pn, ok := envEntry(ic, "POD_NAME")
	if !ok || pn.ValueFrom == nil || pn.ValueFrom.FieldRef == nil || pn.ValueFrom.FieldRef.FieldPath != "metadata.name" {
		t.Fatalf("POD_NAME must come from the downward API: %+v", pn)
	}
	if envOf(ic, "RUN_API_ADDR") != "127.0.0.1:8090" || envOf(h, "RUN_API_ADDR") != "127.0.0.1:8090" {
		t.Fatal("both containers must name the same loopback run API address")
	}
	if got := envOf(ic, "RUNTIME_IDLE_TTL_M"); got != "7" {
		t.Fatalf("RUNTIME_IDLE_TTL_M = %q, want 7", got)
	}
	if _, moved := envEntry(h, "RUNTIME_IDLE_TTL_M"); moved {
		t.Fatal("the idle exit moved to the input-consumer; the harness must not carry it")
	}
	if _, leaked := envEntry(ic, "PROVIDER_KEY"); leaked {
		t.Fatal("the runtime's own env must not reach the input-consumer")
	}
	if _, set := envEntry(ic, "RUN_TIMEOUT_MS"); set {
		t.Fatal("RUN_TIMEOUT_MS is left to the consumer's default when nothing sets it")
	}
}

// The consumer dials the same URL the harness was told, which is the
// context-sync proxy when that sidecar runs, so work boundaries stay observable.
func TestInputConsumerFollowsTheContextSyncProxy(t *testing.T) {
	pod := buildResolved("c1", Resolved{Config: consumerCfg(), ContextSync: syncSpec()})
	if got := envOf(container(pod, "input-consumer"), "CONTROL_URL"); got != "http://127.0.0.1:8099" {
		t.Fatalf("CONTROL_URL = %q, want the sidecar's loopback address", got)
	}
}

// The run timeout resolves profile > runtime > release default.
func TestInputConsumerRunTimeoutPrecedence(t *testing.T) {
	cfg := consumerCfg()
	cfg.RunTimeoutMS = 1000
	if got := envOf(container(build("c1", cfg), "input-consumer"), "RUN_TIMEOUT_MS"); got != "1000" {
		t.Fatalf("release default = %q", got)
	}
	cfg.Env = []corev1.EnvVar{{Name: "RUN_TIMEOUT_MS", Value: "2000"}}
	if got := envOf(container(build("c1", cfg), "input-consumer"), "RUN_TIMEOUT_MS"); got != "2000" {
		t.Fatalf("runtime env = %q", got)
	}
	profile := &agentopsv1alpha1.AgentProfile{}
	profile.Spec.Env = []corev1.EnvVar{{Name: "RUN_TIMEOUT_MS", Value: "3000"}}
	pod := Build(conversation("c1"), profile, mcpcompile.Result{}, "mcp-cm", Resolved{Config: cfg}, "k")
	if got := envOf(container(pod, "input-consumer"), "RUN_TIMEOUT_MS"); got != "3000" {
		t.Fatalf("profile env = %q", got)
	}
}

// Both long-running containers are REGULAR containers and the pod restarts one
// only when it exits non-zero (OnFailure): a killed consumer reattaches, and
// the idle shutdown's exit 0 is final, so the pod ends exactly when the harness
// and the consumer have both exited 0; the sidecars are native and end with them.
func TestPodEndsWhenHarnessAndConsumerExit(t *testing.T) {
	cfg := consumerCfg()
	cfg.EgressProxyImage = "egress-proxy:1"
	pod := buildResolved("c1", Resolved{Config: cfg, ContextSync: syncSpec(),
		EgressMediation: &agentopsv1alpha1.EgressMediation{}})
	if pod.Spec.RestartPolicy != corev1.RestartPolicyOnFailure {
		t.Fatalf("restartPolicy = %q", pod.Spec.RestartPolicy)
	}
	for _, c := range pod.Spec.Containers {
		if c.RestartPolicy != nil {
			t.Fatalf("%s must be a regular container", c.Name)
		}
	}
	for _, name := range []string{"context-sync", egressProxyContainer} {
		c := initContainer(pod, name)
		if c == nil || c.RestartPolicy == nil || *c.RestartPolicy != corev1.ContainerRestartPolicyAlways {
			t.Fatalf("%s must be a native sidecar so it ends with the regular containers", name)
		}
	}
}

// Under mediation the consumer runs as the runtime's uid, never the proxy's,
// so its manager calls ARE redirected through the proxy (which reads the access
// decision from the work unit) while its loopback calls to the harness are not.
func TestInputConsumerIsHardenedLikeTheHarnessUnderMediation(t *testing.T) {
	cfg := medCfg()
	cfg.InputConsumerImage = "input-consumer:1"
	pod := buildMediated(t, cfg, &agentopsv1alpha1.EgressMediation{}, nil)
	for _, name := range []string{"harness", "input-consumer"} {
		sc := container(pod, name).SecurityContext
		if sc == nil || sc.RunAsUser == nil || *sc.RunAsUser != runtimeUID || *sc.RunAsUser == egressProxyUID {
			t.Fatalf("%s must run as the runtime uid", name)
		}
		if sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
			t.Fatalf("%s must deny privilege escalation", name)
		}
	}
}
