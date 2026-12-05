package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// verifyAgentFile's own EvalSymlinks failures are distinct from Lstat's: a
// dangling symlink (its final component never followed) makes Lstat on the
// leaf succeed while filepath.EvalSymlinks on the same path -- or on repoDir
// itself -- fails trying to resolve a target that is not there.

// repoDir itself is a dangling symlink. relPath "." makes the joined path
// equal repoDir exactly, so Lstat succeeds (it sees the symlink) and the
// failure comes from resolving repoDir's own target.
func TestVerifyAgentFileRepoDirUnresolvable(t *testing.T) {
	dir := t.TempDir()
	danglingRepo := filepath.Join(dir, "dangling-repo")
	if err := os.Symlink(filepath.Join(dir, "nowhere"), danglingRepo); err != nil {
		t.Fatal(err)
	}

	err := verifyAgentFile(danglingRepo, ".")
	if err == nil {
		t.Fatal("expected an error resolving an unresolvable repository directory")
	}
	if !strings.Contains(err.Error(), "resolving repository directory") {
		t.Fatalf("got %q, want the repository-directory resolution error named", err.Error())
	}
}

// repoDir is a real directory, but the agent-file leaf itself is a dangling
// symlink inside it -- Lstat sees the symlink (succeeds), EvalSymlinks on
// the full path fails chasing a target that does not exist.
func TestVerifyAgentFileLeafUnresolvable(t *testing.T) {
	repoDir := t.TempDir()
	leaf := filepath.Join(repoDir, "agents.md")
	if err := os.Symlink(filepath.Join(repoDir, "nowhere"), leaf); err != nil {
		t.Fatal(err)
	}

	err := verifyAgentFile(repoDir, "agents.md")
	if err == nil {
		t.Fatal("expected an error resolving the agent file's own symlink")
	}
	if !strings.Contains(err.Error(), "resolving symlinks") {
		t.Fatalf("got %q, want the symlink resolution error named", err.Error())
	}
}
