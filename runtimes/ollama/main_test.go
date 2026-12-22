package main

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/workclient"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// env, envInt and logf were entirely untested (0%) -- main() wires the whole
// process from them, but they are pure enough to test directly.

func TestEnvFallsBackWhenUnset(t *testing.T) {
	os.Unsetenv("AGENTOPS_TEST_ENV_UNSET")
	if got := env("AGENTOPS_TEST_ENV_UNSET", "fallback"); got != "fallback" {
		t.Errorf("got %q, want the default", got)
	}
	t.Setenv("AGENTOPS_TEST_ENV_UNSET", "set")
	if got := env("AGENTOPS_TEST_ENV_UNSET", "fallback"); got != "set" {
		t.Errorf("got %q, want the set value", got)
	}
}

func TestEnvIntParsesFallsBackAndRejectsNonPositive(t *testing.T) {
	name := "AGENTOPS_TEST_ENV_INT"
	os.Unsetenv(name)
	if got := envInt(name, 7); got != 7 {
		t.Errorf("unset: got %d, want the default", got)
	}
	t.Setenv(name, "not-a-number")
	if got := envInt(name, 7); got != 7 {
		t.Errorf("unparseable: got %d, want the default", got)
	}
	t.Setenv(name, "0")
	if got := envInt(name, 7); got != 7 {
		t.Errorf("zero must not override: got %d, want the default", got)
	}
	t.Setenv(name, "-3")
	if got := envInt(name, 7); got != 7 {
		t.Errorf("negative must not override: got %d, want the default", got)
	}
	t.Setenv(name, "42")
	if got := envInt(name, 7); got != 42 {
		t.Errorf("a valid positive value must win: got %d", got)
	}
}

// multi-repo-workspace moved cloning into the `workspace-sync` init
// container: runUnit must run the already-populated workspace as is,
// invoking no git command of its own, and must leave what workspace-sync
// put there untouched. A fake `git` placed first on PATH that fails loudly
// if ever invoked proves the absence, rather than merely asserting the
// removed Repo/Sync symbols are gone.
func TestRunUnitNeverInvokesGit(t *testing.T) {
	bin := t.TempDir()
	marker := filepath.Join(bin, "git-invoked")
	script := "#!/bin/sh\necho \"git invoked: $@\" >> " + marker + "\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	agent, ws := newAgent(t, &scripted{replies: []Message{text("the answer")}})
	sentinel := filepath.Join(ws, "already-here.txt")
	if err := os.WriteFile(sentinel, []byte("workspace-sync put this here"), 0o644); err != nil {
		t.Fatal(err)
	}

	res := runUnit(context.Background(), Builtins{Workspace: ws}, &MCPClient{}, agent, workclient.WorkUnit{PromptText: "q"}, t.Logf)
	if res.Status != "succeeded" {
		t.Fatalf("%+v", res)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the runtime invoked git on a run — it must clone nothing, workspace-sync already populated the workspace")
	}
	got, err := os.ReadFile(sentinel)
	if err != nil || string(got) != "workspace-sync put this here" {
		t.Errorf("the pre-populated workspace must survive untouched, got %q, err=%v", got, err)
	}
}

// safeStringBuilder is a strings.Builder safe to write to from a
// background goroutine (main() running in one) while the test's own
// goroutine reads it.
type safeStringBuilder struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *safeStringBuilder) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *safeStringBuilder) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// fakeOllamaHandler answers the two Ollama routes main() touches.
func fakeOllamaHandler(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/tags":
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"models":[{"name":"test-model"}]}`)
	case "/api/chat":
		io.WriteString(w, `{"message":{"role":"assistant","content":"hello there"},"done":true}`+"\n")
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// main(), driven end to end through one real work unit against fake
// CONTROL_URL/OLLAMA_URL servers: this is the only way to credit main()'s
// own env-defaulting (WORKSPACE/START_DIR), its startup log line and the
// runUnit call site inside the loop, none of which any other test reaches
// -- main() runs forever (an idle TTL of ten minutes), so it is launched in
// a background goroutine the test never waits on; the goroutine is safely
// orphaned once the test binary itself exits.
func TestMainDrivesOneWorkUnitThroughAFakeControlAndOllama(t *testing.T) {
	var polls int32
	var mu sync.Mutex
	var reportedResult string
	done := make(chan struct{})

	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/work" && r.Method == http.MethodGet:
			mu.Lock()
			polls++
			first := polls == 1
			mu.Unlock()
			if !first {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(workclient.WorkUnit{RunID: "run-1", Convo: "convo-main-direct", PromptText: "say hello"})
		case r.URL.Path == "/work/done" && r.Method == http.MethodPost:
			var report struct {
				workclient.RunResult
			}
			json.NewDecoder(r.Body).Decode(&report)
			mu.Lock()
			reportedResult = report.Result
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			close(done)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer control.Close()

	ollama := httptest.NewServer(http.HandlerFunc(fakeOllamaHandler))
	defer ollama.Close()

	workspace := t.TempDir()
	homeDir := t.TempDir()
	t.Setenv("CONTROL_URL", control.URL)
	t.Setenv("CONVO_ID", "convo-main-direct")
	t.Setenv("OLLAMA_URL", ollama.URL)
	t.Setenv("OLLAMA_MODEL", "test-model")
	t.Setenv("POD_NAME", "pod-main-direct")
	t.Setenv("WORKSPACE", workspace)
	t.Setenv("START_DIR", "")
	t.Setenv("HOME", homeDir)
	t.Setenv("RUNTIME_IDLE_TTL_M", "10")
	t.Setenv("MCP_CONFIG", filepath.Join(workspace, "no-such-mcp.json"))

	var out safeStringBuilder
	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				out.Write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()

	go main()

	select {
	case <-done:
	case <-time.After(20 * time.Second):
		os.Stdout = oldStdout
		w.Close()
		t.Fatalf("timed out waiting for the work unit to be reported; captured stdout so far: %q", out.String())
	}
	// give the stdout-draining goroutine a moment to pick up the final writes
	time.Sleep(50 * time.Millisecond)
	os.Stdout = oldStdout
	w.Close()

	mu.Lock()
	result := reportedResult
	mu.Unlock()
	if !strings.Contains(result, "hello there") {
		t.Fatalf("got reported result %q, want it to carry the model's answer", result)
	}
	if !strings.Contains(out.String(), "ollama runtime") || !strings.Contains(out.String(), "workspace="+workspace) {
		t.Fatalf("expected the startup log line naming the workspace, got %q", out.String())
	}
}

func TestLogfWritesALineToStdout(t *testing.T) {
	// logf hardcodes os.Stdout, so redirect the process's own stdout fd for the
	// call -- the only way to observe it without changing the function.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	logf("hello %s", "world")
	w.Close()
	os.Stdout = old
	var buf bytes.Buffer
	buf.ReadFrom(r)
	if got := buf.String(); !strings.HasSuffix(got, "hello world\n") {
		t.Errorf("got %q", got)
	}
}
