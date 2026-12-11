//go:build conformance

package conformance

import (
	"strings"
	"testing"
)

const ollamaContinuityMarker = "MARKER-ALPHA"

// ollamaRequestText is every message of the fake's most recent chat call,
// flattened: what the model was actually shown for that unit.
func ollamaRequestText(t *testing.T, o *FakeOllama) string {
	t.Helper()
	chats := o.Chats()
	if len(chats) == 0 {
		t.Fatal("the fake received no chat request")
	}
	var b strings.Builder
	for _, m := range chats[len(chats)-1].Messages {
		b.WriteString(m.Content)
		b.WriteString("\n")
	}
	return b.String()
}

// TestRuntimeOllamaContinuesItsContextOnEveryUnit drives one ollama process
// through a fresh unit, then a task-framed unit and a reply that each carry
// the handle, and asserts the model was really shown the earlier turns -- plus
// a handle-less control that must not see them.
func TestRuntimeOllamaContinuesItsContextOnEveryUnit(t *testing.T) {
	mgr := NewFakeManager(t, "unused")
	ollama := NewFakeOllama(t)
	const convo = "rt-ollama-continuity"
	bin := build(t, "runtimes/ollama")
	start(t, "runtime-ollama", bin, []string{
		"CONTROL_URL=" + mgr.URL(), "CONVO_ID=" + convo, "OLLAMA_URL=" + ollama.URL(),
		"POD_NAME=test-pod", "WORKSPACE=" + t.TempDir(), "HOME=" + t.TempDir(),
		"RUNTIME_IDLE_TTL_M=10",
	})
	with := func(h string) map[string]any {
		m := map[string]any{"allowedTools": "", "toolsMode": "overwrite"}
		if h != "" {
			m["runtimeContextId"], m["resumeSessionId"] = h, h
		}
		return m
	}

	a := runtimeOllamaRun(t, mgr, runtimeOllamaUnit("cont-a", convo, "please note "+ollamaContinuityMarker, with("")))
	if a.Raw["status"] != "succeeded" {
		t.Fatalf("unit A: %+v", a.Raw)
	}
	h, _ := a.Raw["runtimeContextId"].(string)
	if h == "" || a.Raw["continuity"] != "new" {
		t.Fatalf("unit A must mint a handle with continuity new: %+v", a.Raw)
	}

	const memberResult = "MEMBER-RESULT-BRAVO"
	b := runtimeOllamaRun(t, mgr, runtimeOllamaUnit("cont-b", convo, "The user sent this task:\n\n> "+memberResult, with(h)))
	if b.Raw["status"] != "succeeded" || b.Raw["runtimeContextId"] != h || b.Raw["continuity"] != "continued" {
		t.Fatalf("unit B (task framed) must continue handle %q: %+v", h, b.Raw)
	}
	if got := ollamaRequestText(t, ollama); !strings.Contains(got, ollamaContinuityMarker) {
		t.Fatalf("unit B's model request must replay unit A's turn (%s), got:\n%s", ollamaContinuityMarker, got)
	}

	c := runtimeOllamaRun(t, mgr, runtimeOllamaUnit("cont-c", convo, "a plain reply", with(h)))
	if c.Raw["status"] != "succeeded" || c.Raw["runtimeContextId"] != h || c.Raw["continuity"] != "continued" {
		t.Fatalf("unit C must continue handle %q: %+v", h, c.Raw)
	}
	got := ollamaRequestText(t, ollama)
	if !strings.Contains(got, ollamaContinuityMarker) || !strings.Contains(got, memberResult) {
		t.Fatalf("unit C's model request must replay units A and B, got:\n%s", got)
	}

	// Negative control: no handle, so no memory and a different handle.
	d := runtimeOllamaRun(t, mgr, runtimeOllamaUnit("cont-d", convo, "an unrelated question", with("")))
	if d.Raw["status"] != "succeeded" {
		t.Fatalf("unit D: %+v", d.Raw)
	}
	if dh, _ := d.Raw["runtimeContextId"].(string); dh == "" || dh == h || d.Raw["continuity"] != "new" {
		t.Fatalf("a handle-less unit must start a new context, got %+v (old handle %q)", d.Raw, h)
	}
	if got := ollamaRequestText(t, ollama); strings.Contains(got, ollamaContinuityMarker) {
		t.Fatalf("a handle-less unit must not see unit A's turn, got:\n%s", got)
	}
}
