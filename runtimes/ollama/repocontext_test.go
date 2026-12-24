// RT-5/RT-5.1 (member-shared-workspace, docs/contracts/runtime.md): with
// `repoContext: omit` a runtime must load none of the repository context
// (instruction files, rules, skills, commands, hooks, settings) into the run;
// absent or `load` must behave exactly as before.
//
// This runtime conforms by construction (design.md's conformance table): the
// agent loop reads only the unit's own prompt/system prompt and the ONE
// agent definition named by Agent/AgentFile (the member's own identity, not
// repository context -- RT-5's own carve-out). It has no code path that
// walks or reads CLAUDE.md, AGENTS.md, .claude/rules, .claude/skills,
// .claude/commands, .claude/hooks or .claude/settings*, so RepoContext has
// nothing to toggle. These tests pin that against a real filesystem fixture
// rather than trust a grep.
package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/workclient"
)

// repoContextFixture lays out every file kind RT-5's "repository context"
// definition names, each with its own marker string, under a fresh
// workspace -- plus the one agent definition RT-5 carves out, which must
// still be read.
func repoContextFixture(t *testing.T) (ws string, markers []string) {
	t.Helper()
	ws = t.TempDir()
	files := map[string]string{
		"CLAUDE.md":                   "MARKER-CLAUDE-MD",
		"AGENTS.md":                   "MARKER-AGENTS-MD",
		".claude/rules/ops.md":        "MARKER-RULE",
		".claude/skills/x/SKILL.md":   "MARKER-SKILL",
		".claude/commands/do.md":      "MARKER-COMMAND",
		".claude/hooks/pre.sh":        "MARKER-HOOK",
		".claude/settings.json":       `{"marker":"MARKER-SETTINGS"}`,
		".claude/settings.local.json": `{"marker":"MARKER-SETTINGS-LOCAL"}`,
	}
	for rel, content := range files {
		p := filepath.Join(ws, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		markers = append(markers, content)
	}
	return ws, markers
}

// sentText flattens every message content this run sent to the model, so a
// leaked marker anywhere in the conversation is caught, not just in the
// system prompt.
func sentText(sent [][]Message) string {
	var b strings.Builder
	for _, turn := range sent {
		for _, m := range turn {
			b.WriteString(m.Content)
			b.WriteString("\n")
		}
	}
	return b.String()
}

func agentOver(t *testing.T, ws string, chat chatter) *Agent {
	t.Helper()
	r := NewRegistry()
	Builtins{Workspace: ws, OutputMax: 1024}.Register(r)
	return &Agent{Chat: chat, Registry: r, Store: newStore(t), Workspace: ws, NumCtx: 8192,
		ModelCanCallTools: true, Model: "m", Out: io.Discard, Logf: t.Logf}
}

// TestRepoContextOmitLoadsNoRepositoryContext pins RT-5's "omit" scenario: a
// checkout carrying every repository-context file kind still produces a run
// whose sent messages contain none of their markers.
func TestRepoContextOmitLoadsNoRepositoryContext(t *testing.T) {
	ws, markers := repoContextFixture(t)
	s := &scripted{replies: []Message{text("ok")}}
	a := agentOver(t, ws, s)

	res := a.Run(context.Background(), workclient.WorkUnit{RunID: "r1", Convo: "c", PromptText: "q", RepoContext: "omit"})
	if res.Status != "succeeded" {
		t.Fatalf("%+v", res)
	}
	got := sentText(s.sent)
	for _, marker := range markers {
		if strings.Contains(got, marker) {
			t.Errorf("repoContext=omit: a repository-context marker leaked into the sent messages: %q\nsent: %s", marker, got)
		}
	}
}

// TestRepoContextAbsentBehavesIdenticallyToOmit pins RT-5's "absent/load"
// scenario by proving the negative claim the design makes for this runtime:
// since nothing here ever loads repository context in the first place, an
// absent (or explicit "load") RepoContext must produce EXACTLY the same
// messages as "omit" -- there is nothing for the field to toggle.
func TestRepoContextAbsentBehavesIdenticallyToOmit(t *testing.T) {
	ws, markers := repoContextFixture(t)

	run := func(repoContext string) [][]Message {
		s := &scripted{replies: []Message{text("ok")}}
		a := agentOver(t, ws, s)
		res := a.Run(context.Background(), workclient.WorkUnit{RunID: "r1", Convo: "c", PromptText: "q", RepoContext: repoContext})
		if res.Status != "succeeded" {
			t.Fatalf("repoContext=%q: %+v", repoContext, res)
		}
		return s.sent
	}

	omit := sentText(run("omit"))
	absent := sentText(run(""))
	load := sentText(run("load"))

	if omit != absent {
		t.Errorf("repoContext=omit must send exactly what absent sends:\nomit:   %q\nabsent: %q", omit, absent)
	}
	if omit != load {
		t.Errorf("repoContext=omit must send exactly what explicit load sends:\nomit: %q\nload: %q", omit, load)
	}
	for _, marker := range markers {
		if strings.Contains(absent, marker) || strings.Contains(load, marker) {
			t.Errorf("repository context leaked even with repoContext unset/load, which this runtime never gated: %q", marker)
		}
	}
}

// TestRepoContextNeverSuppressesTheNamedAgentDefinition pins RT-5's carve-out:
// the ONE agent definition Agent/AgentFile names is the member's own
// identity, not repository context, and must still be read -- read under
// RT-3.4, unaffected by RepoContext either way -- so "omit" never defeats a
// narrow member's own declared tools.
func TestRepoContextNeverSuppressesTheNamedAgentDefinition(t *testing.T) {
	ws, _ := repoContextFixture(t)
	if err := os.MkdirAll(filepath.Join(ws, ".claude", "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ".claude", "agents", "ops.md"), []byte("---\ntools: Read\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, repoContext := range []string{"omit", "", "load"} {
		s := &scripted{replies: []Message{text("ok")}}
		a := agentOver(t, ws, s)
		res := a.Run(context.Background(), workclient.WorkUnit{RunID: "r1", Convo: "c", PromptText: "q", Agent: "ops", RepoContext: repoContext})
		if res.Status != "succeeded" {
			t.Fatalf("repoContext=%q: %+v", repoContext, res)
		}
		if n := len(s.calls[0]); n != 1 || s.calls[0][0].Function.Name != "Read" {
			t.Errorf("repoContext=%q must not suppress the named agent definition's own declared tools: advertised %+v", repoContext, s.calls[0])
		}
	}
}

// TestRepoContextFieldOmitemptyMirrorsDispatch pins the wire shape this
// runtime's local mirror of workclient.WorkUnit must keep in step with
// internal/dispatch.WorkUnit: sent only for "omit", absent entirely for
// "load" or unset (the same convention toolsMode's own absent-means-merge
// uses), so an old manager/runtime pair and a new one agree on what silence
// means.
func TestRepoContextFieldOmitemptyMirrorsDispatch(t *testing.T) {
	for _, tc := range []struct {
		repoContext string
		wantField   bool
	}{
		{"omit", true},
		{"", false},
	} {
		raw, err := json.Marshal(workclient.WorkUnit{RunID: "r1", RepoContext: tc.repoContext})
		if err != nil {
			t.Fatal(err)
		}
		body := string(raw)
		if got := strings.Contains(body, `"repoContext"`); got != tc.wantField {
			t.Errorf("repoContext=%q: field present=%v, want %v (body: %s)", tc.repoContext, got, tc.wantField, body)
		}
	}
}
