package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestMainHelperProcess is never a real test: it only runs main() when
// re-invoked as a subprocess by runMainHelper, the standard way to exercise
// a function that calls os.Exit without taking the whole test binary down
// with it.
func TestMainHelperProcess(t *testing.T) {
	if os.Getenv("WSYNC_MAIN_HELPER") != "1" {
		t.Skip("helper process, invoked only by runMainHelper")
	}
	main()
}

// runMainHelper runs this package's main() in a subprocess under the given
// environment overrides, returning its exit code and combined output.
func runMainHelper(t *testing.T, overrides map[string]string) (exitCode int, output string) {
	t.Helper()
	env := filterEnv(os.Environ(), overrides)
	env = append(env, "WSYNC_MAIN_HELPER=1")
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestMainHelperProcess$")
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return exitErr.ExitCode(), string(out)
	}
	t.Fatalf("running helper process: %v", err)
	return -1, string(out)
}

func filterEnv(env []string, overrides map[string]string) []string {
	var out []string
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if _, skip := overrides[k]; skip {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func TestRepoErrorUnwrapsToItsCause(t *testing.T) {
	cause := errors.New("boom")
	e := &repoError{repo: "app", cause: cause}
	if e.Unwrap() != cause {
		t.Fatal("Unwrap should return the wrapped cause")
	}
}

func TestAgentFileErrorUnwrapsToItsCause(t *testing.T) {
	cause := errors.New("boom")
	e := &agentFileError{repo: "app", path: "agents/main.md", cause: cause}
	if e.Unwrap() != cause {
		t.Fatal("Unwrap should return the wrapped cause")
	}
	noRepo := &agentFileError{path: "agents/main.md", cause: cause}
	if !strings.Contains(noRepo.Error(), "workspace root") {
		t.Fatalf("expected the single-repository fallback name, got %q", noRepo.Error())
	}
}

func TestPlural(t *testing.T) {
	if plural(1) != "y" {
		t.Fatal(`plural(1) should be "y"`)
	}
	if plural(2) != "ies" {
		t.Fatal(`plural(2) should be "ies"`)
	}
}

func TestMainExitsZeroWithNoRepositories(t *testing.T) {
	workspace := t.TempDir()
	code, out := runMainHelper(t, map[string]string{envWorkspaceRoot: workspace})
	if code != 0 {
		t.Fatalf("exit code %d, output: %s", code, out)
	}
}

func TestMainExitsNonZeroAndNamesTheCauseOnABadManifest(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "term-log")
	code, out := runMainHelper(t, map[string]string{
		envWorkspaceRoot:      t.TempDir(),
		envWorkspaceRepos:     "not json",
		terminationLogPathEnv: logPath,
	})
	if code == 0 {
		t.Fatalf("expected a non-zero exit, output: %s", out)
	}
	msg := mustReadFile(t, logPath)
	if !strings.Contains(msg, "manifest") {
		t.Fatalf("expected the termination message to name the cause, got %q", msg)
	}
}

func TestMainEndToEndClonesARealRepository(t *testing.T) {
	origin := newOriginRepo(t, map[string]string{"README.md": "hello from main"})
	workspace := t.TempDir()
	code, out := runMainHelper(t, map[string]string{
		envWorkspaceRoot:  workspace,
		envWorkspaceRepos: `[{"name":"app","url":"` + fileURL(t, origin) + `","ref":"main"}]`,
	})
	if code != 0 {
		t.Fatalf("exit code %d, output: %s", code, out)
	}
	if got := mustReadFile(t, filepath.Join(workspace, "README.md")); got != "hello from main" {
		t.Fatalf("got %q", got)
	}
}

// A malformed WORKSPACE_AGENT_FILE fails main() the same way a malformed
// WORKSPACE_REPOS does -- its own "manifest: %w" wrap and non-zero exit,
// distinct from the already-covered WORKSPACE_REPOS case.
func TestMainExitsNonZeroAndNamesTheCauseOnABadAgentFileManifest(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "term-log")
	code, out := runMainHelper(t, map[string]string{
		envWorkspaceRoot:      t.TempDir(),
		envWorkspaceAgentFile: "not json",
		terminationLogPathEnv: logPath,
	})
	if code == 0 {
		t.Fatalf("expected a non-zero exit, output: %s", out)
	}
	msg := mustReadFile(t, logPath)
	if !strings.Contains(msg, "manifest") {
		t.Fatalf("expected the termination message to name the cause, got %q", msg)
	}
}

// main(), called directly (never through the subprocess helper) so a
// SUCCESS path's own log line is credited to THIS process's coverage: a
// subprocess's coverage is only flushed on os.Exit, never on an ordinary
// return, so the zero- and nonzero-repository success logs need an
// in-process call to be measured at all.
//
// Zero repositories: WORKSPACE unset falls back to the package default, and
// main() logs the "no repositories declared" line and returns, touching
// nothing on disk (syncAll is a no-op for an empty list).
func TestMainDirectCallZeroRepositoriesLogsAndReturns(t *testing.T) {
	t.Setenv(envWorkspaceRoot, "")
	t.Setenv(envWorkspaceRepos, "")
	t.Setenv(envWorkspaceAgentFile, "")
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	main()

	if !strings.Contains(buf.String(), "no repositories declared") {
		t.Fatalf("got log output %q, want the no-repositories line", buf.String())
	}
	if !strings.Contains(buf.String(), defaultWorkspaceRoot) {
		t.Fatalf("got log output %q, want it to name the default workspace root %q", buf.String(), defaultWorkspaceRoot)
	}
}

// Nonzero repositories, successfully synced: main() logs the "ready at"
// count line instead, called directly for the same coverage reason above.
func TestMainDirectCallNonzeroRepositoriesLogsReadyCount(t *testing.T) {
	origin := newOriginRepo(t, map[string]string{"f.txt": "x"})
	workspace := t.TempDir()
	t.Setenv(envWorkspaceRoot, workspace)
	t.Setenv(envWorkspaceRepos, `[{"name":"app","url":"`+fileURL(t, origin)+`","ref":"main"}]`)
	t.Setenv(envWorkspaceAgentFile, "")
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	main()

	if !strings.Contains(buf.String(), "1 repository ready") {
		t.Fatalf("got log output %q, want the singular ready-count line", buf.String())
	}
}

// syncAll wraps resolveRepoDir's own "names no repository" failure as
// "agent file: %w" -- reached only once every repository itself has
// already synced without error, so this needs two real repositories (one
// alone short-circuits resolveRepoDir) and an agentFile.Repo matching
// neither.
func TestSyncAllWrapsAnUnresolvedAgentFileRepo(t *testing.T) {
	appOrigin := newOriginRepo(t, map[string]string{"app.txt": "app"})
	infraOrigin := newOriginRepo(t, map[string]string{"infra.txt": "infra"})
	workspace := t.TempDir()
	repos := []RepoEntry{
		{Name: "app", URL: fileURL(t, appOrigin), Ref: "main"},
		{Name: "infra", URL: fileURL(t, infraOrigin), Ref: "main"},
	}
	agentFile := &AgentFileRef{Repo: "ghost-repo", Path: "agents/main.md"}

	err := syncAll(context.Background(), workspace, repos, agentFile, nil)
	if err == nil {
		t.Fatal("expected an error for an agentFile.repo naming no repository")
	}
	if !strings.Contains(err.Error(), "agent file") || !strings.Contains(err.Error(), "ghost-repo") {
		t.Fatalf("got %v, want the \"agent file\" wrap naming the unresolved repo", err)
	}
}

func TestMainEndToEndFailureNamesRepositoryAndOmitsToken(t *testing.T) {
	const token = "end-to-end-planted-token"
	logPath := filepath.Join(t.TempDir(), "term-log")
	workspace := t.TempDir()
	badURL := fileURL(t, filepath.Join(t.TempDir(), "does-not-exist"))
	code, out := runMainHelper(t, map[string]string{
		envWorkspaceRoot:      workspace,
		envWorkspaceRepos:     `[{"name":"app","url":"` + badURL + `","ref":"main","auth":{"type":"https"}}]`,
		"REPO_CRED_0":         token,
		terminationLogPathEnv: logPath,
	})
	if code == 0 {
		t.Fatalf("expected a non-zero exit, output: %s", out)
	}
	if strings.Contains(out, token) {
		t.Fatalf("the token leaked into process output: %q", out)
	}
	msg := mustReadFile(t, logPath)
	if strings.Contains(msg, token) {
		t.Fatalf("the token leaked into the termination message: %q", msg)
	}
	if !strings.Contains(msg, "app") {
		t.Fatalf("expected the termination message to name the repository, got %q", msg)
	}
}
