//go:build conformance

package conformance

import (
	"strings"
	"testing"
)

const piContinuityMarker = "MARKER-ALPHA"

// piRequestText is every message of the provider's most recent completions
// call, flattened: what the model was actually shown for that unit.
func piRequestText(t *testing.T, provider *FakePiProvider) string {
	t.Helper()
	reqs := provider.Requests()
	if len(reqs) == 0 {
		t.Fatal("the provider received no request")
	}
	messages, _ := reqs[len(reqs)-1]["messages"].([]any)
	var b strings.Builder
	for _, raw := range messages {
		if m, _ := raw.(map[string]any); m != nil {
			b.WriteString(piMessageText(m["content"]))
			b.WriteString("\n")
		}
	}
	return b.String()
}

// TestRuntimePiContinuesItsContextOnEveryUnit drives one pi process through a
// fresh unit, then a task-framed unit and a reply that each carry the handle,
// and asserts the model was really shown the earlier turns -- plus a
// handle-less control that must not see them.
func TestRuntimePiContinuesItsContextOnEveryUnit(t *testing.T) {
	mgr := NewFakeManager(t, "unused")
	provider := NewFakePiProvider(t)
	const convo = "rt-pi-continuity"
	startPiRuntime(t, []string{
		"CONTROL_URL=" + mgr.URL(), "CONVO_ID=" + convo, "POD_NAME=test-pod",
		"WORKSPACE=" + t.TempDir(), "HOME=" + t.TempDir(), "RUNTIME_IDLE_TTL_M=10",
		"PI_API_KEY=test-key", "PI_PROVIDER=fake", "PI_PROVIDER_API=openai-completions",
		"PI_BASE_URL=" + provider.URL() + "/v1", "PI_MODEL=fake-model", "REPO_URL=",
	})
	with := func(h string) map[string]any {
		m := map[string]any{"allowedTools": "", "toolsMode": "overwrite"}
		if h != "" {
			m["runtimeContextId"], m["resumeSessionId"] = h, h
		}
		return m
	}

	a := runtimePiRun(t, mgr, runtimePiUnit("cont-a", convo, "please note "+piContinuityMarker, with("")))
	if a.Raw["status"] != "succeeded" {
		t.Fatalf("unit A: %+v", a.Raw)
	}
	h, _ := a.Raw["runtimeContextId"].(string)
	if h == "" || a.Raw["continuity"] != "new" {
		t.Fatalf("unit A must mint a handle with continuity new: %+v", a.Raw)
	}

	const memberResult = "MEMBER-RESULT-BRAVO"
	b := runtimePiRun(t, mgr, runtimePiUnit("cont-b", convo, "The user sent this task:\n\n> "+memberResult, with(h)))
	if b.Raw["status"] != "succeeded" || b.Raw["runtimeContextId"] != h || b.Raw["continuity"] != "continued" {
		t.Fatalf("unit B (task framed) must continue handle %q: %+v", h, b.Raw)
	}
	if got := piRequestText(t, provider); !strings.Contains(got, piContinuityMarker) {
		t.Fatalf("unit B's model request must replay unit A's turn (%s), got:\n%s", piContinuityMarker, got)
	}

	c := runtimePiRun(t, mgr, runtimePiUnit("cont-c", convo, "a plain reply", with(h)))
	if c.Raw["status"] != "succeeded" || c.Raw["runtimeContextId"] != h || c.Raw["continuity"] != "continued" {
		t.Fatalf("unit C must continue handle %q: %+v", h, c.Raw)
	}
	got := piRequestText(t, provider)
	if !strings.Contains(got, piContinuityMarker) || !strings.Contains(got, memberResult) {
		t.Fatalf("unit C's model request must replay units A and B, got:\n%s", got)
	}

	// Negative control: no handle, so no memory and a different handle.
	d := runtimePiRun(t, mgr, runtimePiUnit("cont-d", convo, "an unrelated question", with("")))
	if d.Raw["status"] != "succeeded" {
		t.Fatalf("unit D: %+v", d.Raw)
	}
	if dh, _ := d.Raw["runtimeContextId"].(string); dh == "" || dh == h || d.Raw["continuity"] != "new" {
		t.Fatalf("a handle-less unit must start a new context, got %+v (old handle %q)", d.Raw, h)
	}
	if got := piRequestText(t, provider); strings.Contains(got, piContinuityMarker) {
		t.Fatalf("a handle-less unit must not see unit A's turn, got:\n%s", got)
	}
}
