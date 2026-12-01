package main

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// withZeroFileSizeLimit makes any write of a nonzero-length regular file
// fail with EFBIG for the duration of the test, while SIGXFSZ (which would
// otherwise kill the process outright) is ignored -- the one portable way
// to force os.WriteFile itself to fail without touching permissions, which
// a process running as root ignores entirely. Directory creation
// (os.MkdirTemp) is unaffected: it is not a regular-file write.
func withZeroFileSizeLimit(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("RLIMIT_FSIZE is exercised on Linux only")
	}
	var original syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &original); err != nil {
		t.Fatalf("Getrlimit: %v", err)
	}
	signal.Ignore(syscall.SIGXFSZ)
	zero := syscall.Rlimit{Cur: 0, Max: original.Max}
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &zero); err != nil {
		t.Fatalf("Setrlimit: %v", err)
	}
	t.Cleanup(func() {
		_ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &original)
		signal.Reset(syscall.SIGXFSZ)
	})
}

// grepTreeFor reports whether needle appears in any file under root.
// file:// clones are local, so this walks the whole tree directly rather
// than shelling out to grep.
func grepTreeFor(t *testing.T, root, needle string) bool {
	t.Helper()
	found := false
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		if strings.Contains(string(b), needle) {
			found = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}
	return found
}

func TestHTTPSCredentialNeverReachesTheWorkspace(t *testing.T) {
	const token = "s3cr3t-token-https"
	origin := newOriginRepo(t, map[string]string{"f.txt": "x"})
	workspace := t.TempDir()
	repos := []RepoEntry{{Name: "app", URL: fileURL(t, origin), Ref: "main", Auth: RepoAuth{Type: "https"}}}
	creds := map[int]string{0: token}

	if err := syncAll(context.Background(), workspace, repos, nil, creds); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if grepTreeFor(t, workspace, token) {
		t.Fatal("the https token must never appear under the workspace")
	}
	cfg := mustReadFile(t, filepath.Join(workspace, ".git", "config"))
	if strings.Contains(cfg, token) {
		t.Fatal("the https token must never appear in .git/config")
	}
	url := strings.TrimSpace(mustRunGit(t, workspace, "remote", "get-url", "origin"))
	if url != fileURL(t, origin) {
		t.Fatalf("origin should hold the declared URL, got %q", url)
	}
}

func TestSSHCredentialNeverReachesTheWorkspace(t *testing.T) {
	const key = "-----BEGIN OPENSSH PRIVATE KEY-----\nfake-ssh-key-material\n-----END OPENSSH PRIVATE KEY-----"
	origin := newOriginRepo(t, map[string]string{"f.txt": "x"})
	workspace := t.TempDir()
	repos := []RepoEntry{{Name: "app", URL: fileURL(t, origin), Ref: "main", Auth: RepoAuth{Type: "ssh"}}}
	creds := map[int]string{0: key}

	if err := syncAll(context.Background(), workspace, repos, nil, creds); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if grepTreeFor(t, workspace, "fake-ssh-key-material") {
		t.Fatal("the ssh key must never appear under the workspace")
	}
	cfg := mustReadFile(t, filepath.Join(workspace, ".git", "config"))
	if strings.Contains(cfg, "fake-ssh-key-material") {
		t.Fatal("the ssh key must never appear in .git/config")
	}
}

func TestTwoRepositoriesTwoKeysStayApart(t *testing.T) {
	appOrigin := newOriginRepo(t, map[string]string{"app.txt": "app"})
	infraOrigin := newOriginRepo(t, map[string]string{"infra.txt": "infra"})
	workspace := t.TempDir()
	repos := []RepoEntry{
		{Name: "app", URL: fileURL(t, appOrigin), Ref: "main", Auth: RepoAuth{Type: "ssh"}},
		{Name: "infra", URL: fileURL(t, infraOrigin), Ref: "main", Auth: RepoAuth{Type: "ssh"}},
	}
	creds := map[int]string{0: "app-key-material", 1: "infra-key-material"}

	if err := syncAll(context.Background(), workspace, repos, nil, creds); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if grepTreeFor(t, workspace, "app-key-material") || grepTreeFor(t, workspace, "infra-key-material") {
		t.Fatal("no key should reach either cloned repository's tree")
	}
}

func TestGitEnvForCredentialFilesLiveOutsideAnyGivenDirectory(t *testing.T) {
	workspace := t.TempDir()
	repo := RepoEntry{Name: "app", Auth: RepoAuth{Type: "ssh"}}
	cred, err := gitEnvFor(0, repo, map[int]string{0: "key-material"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer cred.cleanup()

	var sshCmd string
	for _, kv := range cred.env {
		if strings.HasPrefix(kv, "GIT_SSH_COMMAND=") {
			sshCmd = kv
		}
	}
	if sshCmd == "" {
		t.Fatal("expected a GIT_SSH_COMMAND entry")
	}
	if strings.Contains(sshCmd, workspace) {
		t.Fatalf("the ssh key file must not be placed under a workspace path, got %q", sshCmd)
	}
	if strings.Contains(sshCmd, "key-material") {
		t.Fatal("the key material must never appear on the command line, only in the file it points to")
	}
}

func TestGitEnvForMissingCredentialFailsFast(t *testing.T) {
	if _, err := gitEnvFor(0, RepoEntry{Name: "app", Auth: RepoAuth{Type: "https"}}, map[int]string{}); err == nil {
		t.Fatal("expected an error when auth.type is declared but no credential is supplied")
	}
}

// gitEnvFor's ssh branch fails fast the same way the https branch does when
// no credential value is supplied for the declared position.
func TestGitEnvForMissingSSHCredentialFailsFast(t *testing.T) {
	_, err := gitEnvFor(0, RepoEntry{Name: "app", Auth: RepoAuth{Type: "ssh"}}, map[int]string{})
	if err == nil {
		t.Fatal("expected an error when auth.type ssh is declared but no key is supplied")
	}
	if !strings.Contains(err.Error(), repoCredEnv(0)) {
		t.Fatalf("error must name the missing env var, got %v", err)
	}
}

// An unrecognized auth.type is refused outright, not silently treated as
// unauthenticated.
func TestGitEnvForUnknownAuthTypeFails(t *testing.T) {
	_, err := gitEnvFor(0, RepoEntry{Name: "app", Auth: RepoAuth{Type: "carrier-pigeon"}}, map[int]string{})
	if err == nil {
		t.Fatal("expected an error for an unrecognized auth.type")
	}
	if !strings.Contains(err.Error(), "carrier-pigeon") {
		t.Fatalf("error must name the unknown type, got %v", err)
	}
}

// gitEnvFor propagates writeAskpassScript's own failure (its credential
// directory cannot be created) rather than masking it.
func TestGitEnvForPropagatesAskpassWriteFailure(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "does-not-exist"))
	_, err := gitEnvFor(0, RepoEntry{Name: "app", Auth: RepoAuth{Type: "https"}}, map[int]string{0: "tok"})
	if err == nil {
		t.Fatal("expected the askpass script's own directory-creation failure to propagate")
	}
}

// gitEnvFor propagates writeSSHKeyFile's own failure the same way.
func TestGitEnvForPropagatesSSHKeyWriteFailure(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "does-not-exist"))
	_, err := gitEnvFor(0, RepoEntry{Name: "app", Auth: RepoAuth{Type: "ssh"}}, map[int]string{0: "key-material"})
	if err == nil {
		t.Fatal("expected the ssh key file's own directory-creation failure to propagate")
	}
}

// writeAskpassScript, called directly: its own credential-directory
// creation can fail (no writable TMPDIR), and its own script write can fail
// (the filesystem refuses a nonzero-length write) -- both must be reported,
// and the latter must still clean up the directory it already made.
func TestWriteAskpassScriptDirectoryCreationFails(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "does-not-exist"))
	_, _, err := writeAskpassScript("tok")
	if err == nil || !strings.Contains(err.Error(), "creating credential directory") {
		t.Fatalf("got %v, want a directory-creation error", err)
	}
}

func TestWriteAskpassScriptWriteFailureCleansUpTheDirectory(t *testing.T) {
	withZeroFileSizeLimit(t)
	path, cleanup, err := writeAskpassScript("tok")
	if err == nil || !strings.Contains(err.Error(), "writing askpass script") {
		t.Fatalf("got path=%q cleanup-non-nil=%v err=%v, want a write error", path, cleanup != nil, err)
	}
	if cleanup != nil {
		t.Fatal("a failed write must not hand back a cleanup the caller is told to run")
	}
}

// writeSSHKeyFile, the same two failures.
func TestWriteSSHKeyFileDirectoryCreationFails(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "does-not-exist"))
	_, _, err := writeSSHKeyFile("key-material")
	if err == nil || !strings.Contains(err.Error(), "creating credential directory") {
		t.Fatalf("got %v, want a directory-creation error", err)
	}
}

func TestWriteSSHKeyFileWriteFailureCleansUpTheDirectory(t *testing.T) {
	withZeroFileSizeLimit(t)
	path, cleanup, err := writeSSHKeyFile("key-material")
	if err == nil || !strings.Contains(err.Error(), "writing ssh key") {
		t.Fatalf("got path=%q cleanup-non-nil=%v err=%v, want a write error", path, cleanup != nil, err)
	}
	if cleanup != nil {
		t.Fatal("a failed write must not hand back a cleanup the caller is told to run")
	}
}

// collectCredentials skips an env var that merely carries the REPO_CRED_
// prefix without a valid numeric position -- never panics, never pretends
// it names a repository.
func TestCollectCredentialsSkipsNonNumericSuffix(t *testing.T) {
	t.Setenv("REPO_CRED_abc", "stray-value")
	t.Setenv("REPO_CRED_2", "real-value")
	creds := collectCredentials()
	if _, ok := creds[2]; !ok || creds[2] != "real-value" {
		t.Fatalf("expected position 2 to be read, got %v", creds)
	}
	for k, v := range creds {
		if v == "stray-value" {
			t.Fatalf("a non-numeric suffix must never be collected, got position %d = %q", k, v)
		}
	}
}
