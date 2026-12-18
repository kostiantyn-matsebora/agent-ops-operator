package runtimepod

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

const (
	// HarnessContainer is the container running the vendor runtime, which
	// serves the run API (conversation-inputs-on-convoy-queues D13). It was
	// named for a retired word. The reconciler's start check and the console
	// both key on this name.
	HarnessContainer = "harness"

	// InputConsumerContainer is the one container that speaks the queue
	// protocol for the pod's conversation (D12).
	InputConsumerContainer = "input-consumer"

	// RunAPIAddr is where the harness serves the run API and where the
	// input-consumer dials it. Loopback: the two share a network namespace and
	// nothing else may reach it. The egress redirect leaves loopback alone, so
	// this traffic is never mediated.
	RunAPIAddr = "127.0.0.1:8090"

	// envRunTimeoutMS is the one env name an adopter may set, on an
	// AgentRuntime or a profile, to move the input-consumer's run timeout.
	envRunTimeoutMS = "RUN_TIMEOUT_MS"
)

// inputConsumerContainer builds the container beside the harness.
//
// A REGULAR container, deliberately. The pod ends only when every container
// has exited, and the two sidecars (context-sync, egress-proxy) are native
// sidecars the kubelet stops once the regular containers are done.
//
// The pod's restartPolicy is OnFailure, and that is a decision the whole pod
// shares: a container that exits non-zero is restarted in place by the kubelet
// (with its own back-off), and one that exits 0 is final.
//
//   - A killed or crashed input-consumer comes back, asks GET /work with its
//     identity and gets the unit it still holds, and reattaches to the run
//     (specs/input-consumer, "A restarted input-consumer reattaches"). Under
//     Never nothing restarted it, and the pod sat Running with a dead consumer
//     for good.
//   - A dead harness is the same: the consumer fails the claim with
//     harness-exited and exits non-zero, the kubelet restarts it, and the
//     harness container's own restart brings a fresh harness.
//   - The idle exit is exit 0 on both sides (POST /shutdown ends the harness
//     with 0, then the consumer returns 0), so the pod reaches Succeeded and
//     nothing is restarted. A harness that ignores a cancel exits 1 on purpose
//     and is restarted, which is what stops the run.
//
// What Never did for free is now the reconciler's job. A container that keeps
// crashing leaves the pod in phase Running, so the pod's CrashLoopBackOff is
// read off its container statuses (controller.crashLoopingContainer) and the
// pod is reaped with its claim failed, and an init container that fails (the
// workspace clone) is restarted in place instead of failing the pod, so that
// too is read off the statuses (controller.failedInitContainer).
//
// It gets NO credential, no volume and none of the runtime's env: it holds
// only the identity it needs to claim work and the loopback address of the
// harness. A provider key in the runtime's env never reaches it.
//
// CONTROL_URL is the harness's own value — the context-sync proxy when that
// sidecar runs — so the work boundaries still pass through it, and the egress
// proxy still sees the work unit it reads the access decision from.
func inputConsumerContainer(conv *state.ConversationRecord, cfg Config, controlURL string,
	profile *agentopsv1alpha1.AgentProfile) corev1.Container {

	env := []corev1.EnvVar{
		{Name: "CONTROL_URL", Value: controlURL},
		{Name: "CONVO_ID", Value: conv.ID},
		{Name: "POD_NAME", ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"},
		}},
		{Name: "RUN_API_ADDR", Value: RunAPIAddr},
		{Name: "RUNTIME_IDLE_TTL_M", Value: itoa(cfg.IdleTTLMinutes)},
	}
	if v := runTimeoutMS(cfg, profile); v != "" {
		env = append(env, corev1.EnvVar{Name: envRunTimeoutMS, Value: v})
	}
	return corev1.Container{
		Name:  InputConsumerContainer,
		Image: cfg.InputConsumerImage,
		Env:   env,
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("10m"),
				corev1.ResourceMemory: resource.MustParse("32Mi"),
			},
		},
	}
}

// runTimeoutMS resolves the run timeout: the profile's env beats the runtime's,
// which beats the release-wide default. A plain string, so a value the consumer
// cannot parse reaches it as written and fails there, loudly, rather than being
// silently replaced here.
func runTimeoutMS(cfg Config, profile *agentopsv1alpha1.AgentProfile) string {
	out := ""
	if cfg.RunTimeoutMS > 0 {
		out = itoa(cfg.RunTimeoutMS)
	}
	for _, e := range cfg.Env {
		if e.Name == envRunTimeoutMS && e.Value != "" {
			out = e.Value
		}
	}
	for _, e := range profile.Spec.Env {
		if e.Name == envRunTimeoutMS && e.Value != "" {
			out = e.Value
		}
	}
	return out
}
