package integration

import (
	"strings"
	"testing"
)

// The manager builds every runtime pod with an input-consumer container
// (conversation-inputs-on-convoy-queues D12) and refuses to start without the
// image, so the chart must always hand it one.
func TestInputConsumerImageRendersByDefault(t *testing.T) {
	out := helmTemplate(t)
	got := envValue(t, out, "INPUT_CONSUMER_IMAGE")
	if !strings.Contains(got, "agentops-input-consumer:") {
		t.Fatalf("INPUT_CONSUMER_IMAGE = %q, want the published input-consumer image", got)
	}
	if got := envValue(t, out, "RUN_TIMEOUT_MS"); got != "3600000" {
		t.Fatalf("RUN_TIMEOUT_MS = %q, want 3600000", got)
	}
}

func TestInputConsumerImageAndTimeoutCanBeOverridden(t *testing.T) {
	out := helmTemplate(t,
		"--set", "global.agentops.runtimeDefaults.inputConsumer.image=example/ic:9",
		"--set", "global.agentops.runtimeDefaults.inputConsumer.runTimeoutMs=120000")
	if got := envValue(t, out, "INPUT_CONSUMER_IMAGE"); got != "example/ic:9" {
		t.Fatalf("INPUT_CONSUMER_IMAGE = %q", got)
	}
	if got := envValue(t, out, "RUN_TIMEOUT_MS"); got != "120000" {
		t.Fatalf("RUN_TIMEOUT_MS = %q", got)
	}
}

// An empty image is NOT a way to switch the consumer off, unlike the sidecar
// images: it fails the render instead of shipping a manager that cannot start.
func TestInputConsumerImageCannotBeBlank(t *testing.T) {
	msg := helmTemplateErr(t, "--set", "global.agentops.runtimeDefaults.inputConsumer.image=")
	if !strings.Contains(msg, "inputConsumer.image is required") {
		t.Fatalf("want the required-image error, got:\n%s", msg)
	}
}
