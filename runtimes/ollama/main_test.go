package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	runtimehost "github.com/kostiantyn-matsebora/agent-ops-operator/runtimes/host/go"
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

	res := runUnit(context.Background(), Builtins{Workspace: ws}, &MCPClient{}, agent, WorkUnit{PromptText: "q"}, t.Logf)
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

// The harness, driven end to end through the run API it serves: one work
// unit against a fake Ollama, the report read from GET /run/{id}. This
// credits newHarness's env-defaulting (WORKSPACE/START_DIR), its startup log
// line and Execute, none of which any other test reaches.
func TestHarnessRunsOneUnitThroughTheRunAPIAndAFakeOllama(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(fakeOllamaHandler))
	defer ollama.Close()

	workspace := t.TempDir()
	t.Setenv("OLLAMA_URL", ollama.URL)
	t.Setenv("OLLAMA_MODEL", "test-model")
	t.Setenv("WORKSPACE", workspace)
	t.Setenv("START_DIR", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MCP_CONFIG", filepath.Join(workspace, "no-such-mcp.json"))

	var out safeStringBuilder
	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	drained := make(chan struct{})
	go func() {
		defer close(drained)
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
	h, closeMCP, err := newHarness(context.Background())
	if err != nil {
		os.Stdout = oldStdout
		t.Fatal(err)
	}
	defer closeMCP()
	srv := httptest.NewServer(runtimehost.New(h, runtimehost.WithRetryAfter(time.Second)).Handler())
	defer srv.Close()

	unit, _ := json.Marshal(WorkUnit{RunID: "run-1", Convo: "convo-main-direct", PromptText: "say hello"})
	reqBody := `{"runId":"run-1","unit":` + string(unit) + `}`
	post, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/run", strings.NewReader(reqBody))
	resp, err := srv.Client().Do(post)
	if err != nil {
		os.Stdout = oldStdout
		t.Fatal(err)
	}
	resp.Body.Close()
	var status struct {
		State  string
		Report RunResult
	}
	deadline := time.Now().Add(20 * time.Second)
	for status.State != runtimehost.StateCompleted && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		poll, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/run/run-1", http.NoBody)
		got, err := srv.Client().Do(poll)
		if err != nil {
			os.Stdout = oldStdout
			t.Fatal(err)
		}
		_ = json.NewDecoder(got.Body).Decode(&status)
		got.Body.Close()
	}
	os.Stdout = oldStdout
	w.Close()
	<-drained

	if status.State != runtimehost.StateCompleted || !strings.Contains(status.Report.Result, "hello there") || status.Report.Status != "succeeded" {
		t.Fatalf("state=%q report=%+v", status.State, status.Report)
	}
	if !strings.Contains(out.String(), "ollama runtime") || !strings.Contains(out.String(), "workspace="+workspace) {
		t.Fatalf("expected the startup log line naming the workspace, got %q", out.String())
	}
}

// errTest stands in for a transport failure Check could return.
var errTest = errors.New("test: endpoint unreachable")

// captureStdout redirects the process's own stdout fd for fn's duration --
// the only way to observe logf, which hardcodes os.Stdout, without changing
// the function under test.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	fn()
	w.Close()
	os.Stdout = old
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(r); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestLogStartupCheck(t *testing.T) {
	cases := []struct {
		name       string
		info       ModelInfo
		err        error
		configured string
		// model is what Check already resolved onto o.Model -- usually the
		// same as configured, except when none was configured and Check
		// auto-picked the server's only model.
		model string
		want  string
	}{
		{"endpoint unreachable", ModelInfo{}, errTest, "", "", "FAILED"},
		{"no model configured", ModelInfo{Models: []string{"a", "b"}}, nil, "", "", "NO MODEL CONFIGURED"},
		{"configured model absent", ModelInfo{Present: false}, nil, "llama3", "llama3", "NOT PRESENT"},
		{"configured model present", ModelInfo{Present: true, Tools: true}, nil, "llama3", "llama3", "present, tools=true"},
		{"only model chosen with none configured", ModelInfo{Present: true}, nil, "", "only-model", "chosen because OLLAMA_MODEL is unset"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o := &Ollama{URL: "http://ollama.example", Model: c.model}
			got := captureStdout(t, func() { logStartupCheck(o, c.info, c.err, c.configured) })
			if !strings.Contains(got, c.want) {
				t.Errorf("got %q, want it to contain %q", got, c.want)
			}
		})
	}
}

func TestNewHarnessLogsABadMCPConfig(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(fakeOllamaHandler))
	defer ollama.Close()

	bad := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(bad, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OLLAMA_URL", ollama.URL)
	t.Setenv("MCP_CONFIG", bad)
	t.Setenv("WORKSPACE", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	got := captureStdout(t, func() {
		_, closeMCP, err := newHarness(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		closeMCP()
	})
	if !strings.Contains(got, "[mcp] config:") || !strings.Contains(got, "no MCP tools this pod") {
		t.Errorf("got %q, want the bad-config line logged", got)
	}
}

func TestServeExitsOneWhenOllamaURLIsMissing(t *testing.T) {
	t.Setenv("OLLAMA_URL", "")
	ctx, cancel := context.WithCancel(context.Background())
	if got := serve(ctx, cancel); got != 1 {
		t.Fatalf("got %d, want 1", got)
	}
}

// TestServeRunsUntilCtxEndsThenExitsZero drives serve with an ordinary
// cancellable context standing in for the real signal one main() builds, the
// run API bound to an ephemeral loopback port so the test claims no fixed
// one.
func TestServeRunsUntilCtxEndsThenExitsZero(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(fakeOllamaHandler))
	defer ollama.Close()

	t.Setenv("OLLAMA_URL", ollama.URL)
	t.Setenv("OLLAMA_MODEL", "test-model")
	t.Setenv("WORKSPACE", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("RUN_API_ADDR", "127.0.0.1:0")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	captureStdout(t, func() {
		go func() { done <- serve(ctx, cancel) }()
		time.Sleep(100 * time.Millisecond)
		cancel()
		select {
		case got := <-done:
			if got != 0 {
				t.Errorf("got %d, want 0", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("serve did not return after ctx was cancelled")
		}
	})
}

func TestNewHarnessNamesAMissingOllamaURL(t *testing.T) {
	t.Setenv("OLLAMA_URL", "")
	if _, _, err := newHarness(context.Background()); err == nil || !strings.Contains(err.Error(), "OLLAMA_URL") {
		t.Fatalf("got %v", err)
	}
}

func TestExecuteRefusesAUnitThatIsNotAWorkUnit(t *testing.T) {
	h := &harness{}
	if _, err := h.Execute(context.Background(), json.RawMessage(`[1]`)); err == nil || !strings.Contains(err.Error(), "decode work unit") {
		t.Fatalf("got %v", err)
	}
}

func TestReadyIsImmediate(t *testing.T) {
	if err := (&harness{}).Ready(context.Background()); err != nil {
		t.Fatal(err)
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
