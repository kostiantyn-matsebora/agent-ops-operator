// Error-injection tests for sync.go's own defensive branches: every one of
// these is reached only when the filesystem itself refuses an operation
// (not-a-directory, immutable, already-non-empty), never by a malformed
// manifest -- those are exercised elsewhere. Each failure is engineered
// BEFORE the call under test runs, deterministically, with no race.
package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// blockWithFile pre-creates a plain file at path, so any later os.MkdirAll
// or os.ReadDir expecting a directory there fails with ENOTDIR instead of
// ENOENT.
func blockWithFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("blocking"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// chattrImmutable marks path immutable for the duration of the test, so
// even this process's own root privilege cannot remove, rename into, or
// write to it afterward -- the one portable way to force a deletion/write
// failure that DAC_OVERRIDE would otherwise let root's own test process
// sail through. Skips the test outright when the filesystem backing the
// scratch directory does not support the attribute (e.g. overlay/tmpfs).
func chattrImmutable(t *testing.T, path string) {
	t.Helper()
	if out, err := exec.Command("chattr", "+i", path).CombinedOutput(); err != nil {
		t.Skipf("filesystem does not support the immutable attribute here: %v: %s", err, out)
	}
	t.Cleanup(func() {
		_ = exec.Command("chattr", "-i", path).Run()
	})
}

// dirHasEntries propagates a real (non-"does not exist") ReadDir failure
// rather than reporting "absent" for it.
func TestDirHasEntriesPropagatesNonNotExistError(t *testing.T) {
	root := t.TempDir()
	blocker := filepath.Join(root, "not-a-dir")
	blockWithFile(t, blocker)
	dest := filepath.Join(blocker, "child") // blocker is a FILE, not a directory

	_, err := dirHasEntries(dest)
	if err == nil {
		t.Fatal("expected a real error, not the absent-directory nil case")
	}
	if os.IsNotExist(err) {
		t.Fatalf("got an IsNotExist error, want the distinct not-a-directory failure: %v", err)
	}
}

// SyncRepo wraps dirHasEntries's own non-"does not exist" failure as
// "checking %s: %w" rather than treating it as "nothing here yet".
func TestSyncRepoWrapsDirHasEntriesError(t *testing.T) {
	root := t.TempDir()
	blocker := filepath.Join(root, "workspace-is-a-file")
	blockWithFile(t, blocker)
	// A single-repository layout: dest == WorkspaceRoot == the blocking file.
	s := &Syncer{WorkspaceRoot: filepath.Join(blocker, "child"), Repos: []RepoEntry{{Name: "app"}}}

	err := s.SyncRepo(context.Background(), 0, s.Repos[0])
	if err == nil || !strings.Contains(err.Error(), "checking") {
		t.Fatalf("got %v, want the \"checking <dest>\" wrap", err)
	}
}

// A marker surviving as a non-empty directory (never written by this
// component, but conceivable after an external interference) cannot simply
// be removed with os.Remove -- SyncRepo must report that rather than loop
// forever or silently give up.
func TestSyncRepoWrapsStaleMarkerRemovalFailure(t *testing.T) {
	workspace := t.TempDir()
	// Two repositories, so dest (workspace/app) is a directory SEPARATE
	// from where the marker lives (workspace/.agentops/sync) -- the single-
	// repository layout can never have a marker survive with dest absent,
	// since dest IS the workspace root the marker's own .agentops lives
	// under.
	repos := []RepoEntry{{Name: "app"}, {Name: "infra"}}
	marker := markerPath(workspace, "app")
	if err := os.MkdirAll(marker, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(marker, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Syncer{WorkspaceRoot: workspace, Repos: repos}

	err := s.SyncRepo(context.Background(), 0, repos[0])
	if err == nil || !strings.Contains(err.Error(), "removing stale marker") {
		t.Fatalf("got %v, want the \"removing stale marker\" wrap", err)
	}
}

// clearRepoDir: an absent destination is simply nothing to clear.
func TestClearRepoDirMissingDirIsANoOp(t *testing.T) {
	if err := clearRepoDir(filepath.Join(t.TempDir(), "never-existed"), false); err != nil {
		t.Fatalf("got %v, want nil for an absent directory", err)
	}
}

// clearRepoDir propagates any OTHER ReadDir failure rather than treating it
// as absent.
func TestClearRepoDirPropagatesNonNotExistReadDirError(t *testing.T) {
	root := t.TempDir()
	blocker := filepath.Join(root, "blocker")
	blockWithFile(t, blocker)
	err := clearRepoDir(filepath.Join(blocker, "child"), false)
	if err == nil || os.IsNotExist(err) {
		t.Fatalf("got %v, want a real, non-not-exist error", err)
	}
}

// clearRepoDir propagates a RemoveAll failure on one of dest's own entries.
func TestClearRepoDirPropagatesRemoveAllFailure(t *testing.T) {
	dest := t.TempDir()
	stuck := filepath.Join(dest, "stuck.txt")
	if err := os.WriteFile(stuck, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	chattrImmutable(t, stuck)

	if err := clearRepoDir(dest, false); err == nil {
		t.Fatal("expected the immutable entry's removal to fail")
	}
}

// SyncRepo wraps clearRepoDir's own failure as "clearing partial clone: %w".
func TestSyncRepoWrapsClearRepoDirFailure(t *testing.T) {
	workspace := t.TempDir()
	repo := RepoEntry{Name: "app"}
	// No marker: dirPresent alone routes into clearRepoDir.
	stuck := filepath.Join(workspace, "stuck.txt")
	if err := os.WriteFile(stuck, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	chattrImmutable(t, stuck)
	s := &Syncer{WorkspaceRoot: workspace, Repos: []RepoEntry{repo}}

	err := s.SyncRepo(context.Background(), 0, repo)
	if err == nil || !strings.Contains(err.Error(), "clearing partial clone") {
		t.Fatalf("got %v, want the \"clearing partial clone\" wrap", err)
	}
}

// cloneRepo wraps gitEnvFor's own credential failure as "credentials: %w".
func TestCloneRepoWrapsCredentialError(t *testing.T) {
	workspace := t.TempDir()
	repo := RepoEntry{Name: "app", URL: "https://example.invalid/app.git", Auth: RepoAuth{Type: "https"}}
	s := &Syncer{WorkspaceRoot: workspace, Repos: []RepoEntry{repo}, Creds: map[int]string{}}

	err := s.cloneRepo(context.Background(), 0, repo, filepath.Join(workspace))
	if err == nil || !strings.Contains(err.Error(), "credentials:") {
		t.Fatalf("got %v, want the \"credentials:\" wrap", err)
	}
}

// cloneRepo wraps a failure creating its OWN scratch root (.agentops/tmp)
// as "creating scratch directory: %w" -- distinct from the MkdirTemp
// failure below, which happens once that root already exists.
func TestCloneRepoWrapsScratchRootCreationFailure(t *testing.T) {
	workspace := t.TempDir()
	blockWithFile(t, filepath.Join(workspace, agentopsDirName))
	repo := RepoEntry{Name: "app", URL: "https://example.invalid/app.git"}
	s := &Syncer{WorkspaceRoot: workspace, Repos: []RepoEntry{repo}}

	err := s.cloneRepo(context.Background(), 0, repo, filepath.Join(workspace, "app"))
	if err == nil || !strings.Contains(err.Error(), "creating scratch directory") {
		t.Fatalf("got %v, want the \"creating scratch directory\" wrap", err)
	}
}

// cloneRepo wraps a failure creating the per-clone TEMP directory under an
// already-existing scratch root -- the root's own creation (a no-op, since
// it exists already) succeeds, but MkdirTemp inside an IMMUTABLE root
// cannot add the new entry.
func TestCloneRepoWrapsScratchTempCreationFailure(t *testing.T) {
	workspace := t.TempDir()
	tmpRoot := filepath.Join(workspace, agentopsDirName, "tmp")
	if err := os.MkdirAll(tmpRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	chattrImmutable(t, tmpRoot)
	repo := RepoEntry{Name: "app", URL: "https://example.invalid/app.git"}
	s := &Syncer{WorkspaceRoot: workspace, Repos: []RepoEntry{repo}}

	err := s.cloneRepo(context.Background(), 0, repo, filepath.Join(workspace, "app"))
	if err == nil || !strings.Contains(err.Error(), "creating scratch directory") {
		t.Fatalf("got %v, want the \"creating scratch directory\" wrap", err)
	}
}

// cloneRepo wraps a failure creating the FINAL destination directory (after
// a successful clone into scratch) as "creating directory: %w" -- dest
// already exists as a plain file, blocking it.
func TestCloneRepoWrapsDestinationCreationFailure(t *testing.T) {
	origin := newOriginRepo(t, map[string]string{"f.txt": "x"})
	workspace := t.TempDir()
	dest := filepath.Join(workspace, "app")
	blockWithFile(t, dest)
	repo := RepoEntry{Name: "app", URL: fileURL(t, origin), Ref: "main"}
	s := &Syncer{WorkspaceRoot: workspace, Repos: []RepoEntry{repo}}

	err := s.cloneRepo(context.Background(), 0, repo, dest)
	if err == nil || !strings.Contains(err.Error(), "creating directory") {
		t.Fatalf("got %v, want the \"creating directory\" wrap", err)
	}
}

// moveTreeInto propagates a ReadDir failure on an absent source outright.
func TestMoveTreeIntoPropagatesReadDirError(t *testing.T) {
	err := moveTreeInto(filepath.Join(t.TempDir(), "never-existed"), t.TempDir())
	if err == nil {
		t.Fatal("expected an error reading a nonexistent source")
	}
}

// moveTreeInto wraps an individual entry's Rename failure, naming the
// entry -- renaming a plain file onto an existing, non-empty directory of
// the same name always fails (EISDIR), regardless of permissions.
func TestMoveTreeIntoWrapsRenameFailure(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	blockingDir := filepath.Join(dest, "f.txt")
	if err := os.MkdirAll(blockingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blockingDir, "nested.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := moveTreeInto(src, dest)
	if err == nil || !strings.Contains(err.Error(), "moving") || !strings.Contains(err.Error(), "f.txt") {
		t.Fatalf("got %v, want the \"moving f.txt into place\" wrap", err)
	}
}

// excludeAgentopsDir propagates a failure creating .git/info when that
// path is blocked by a plain file instead.
func TestExcludeAgentopsDirMkdirAllFailure(t *testing.T) {
	dest := t.TempDir()
	blockWithFile(t, filepath.Join(dest, ".git", "info"))
	if err := excludeAgentopsDir(dest); err == nil {
		t.Fatal("expected a MkdirAll failure when .git/info is blocked by a file")
	}
}

// excludeAgentopsDir is a no-op once the exclude file already carries the
// line -- a second run (or retry) must not duplicate it.
func TestExcludeAgentopsDirAlreadyExcludedIsANoOp(t *testing.T) {
	dest := t.TempDir()
	excludePath := filepath.Join(dest, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		t.Fatal(err)
	}
	original := "# pre-existing\n" + agentopsDirName + "/\n"
	if err := os.WriteFile(excludePath, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := excludeAgentopsDir(dest); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := mustReadFile(t, excludePath)
	if got != original {
		t.Fatalf("an already-excluded file must be left untouched, got %q", got)
	}
}

// excludeAgentopsDir propagates a failure OPENING the exclude file for
// append when one already exists and is immutable.
func TestExcludeAgentopsDirOpenFileFailure(t *testing.T) {
	dest := t.TempDir()
	excludePath := filepath.Join(dest, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(excludePath, []byte("# nothing relevant yet\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	chattrImmutable(t, excludePath)

	if err := excludeAgentopsDir(dest); err == nil {
		t.Fatal("expected opening an immutable exclude file for append to fail")
	}
}

// writeMarker propagates a failure creating its own marker directory.
func TestWriteMarkerMkdirAllFailure(t *testing.T) {
	workspace := t.TempDir()
	blockWithFile(t, syncMarkerDir(workspace))
	s := &Syncer{WorkspaceRoot: workspace}

	if err := s.writeMarker("app"); err == nil {
		t.Fatal("expected a MkdirAll failure when the marker directory is blocked by a file")
	}
}

// SyncRepo wraps writeMarker's own failure as "writing completion marker:
// %w" -- reached only once a real clone has already succeeded.
func TestSyncRepoWrapsWriteMarkerFailure(t *testing.T) {
	appOrigin := newOriginRepo(t, map[string]string{"app.txt": "app"})
	infraOrigin := newOriginRepo(t, map[string]string{"infra.txt": "infra"})
	workspace := t.TempDir()
	repos := []RepoEntry{
		{Name: "app", URL: fileURL(t, appOrigin), Ref: "main"},
		{Name: "infra", URL: fileURL(t, infraOrigin), Ref: "main"},
	}
	// Blocked AFTER the repos are declared but BEFORE SyncRepo runs: the
	// clone itself never touches this path, only writeMarker does.
	blockWithFile(t, syncMarkerDir(workspace))
	s := &Syncer{WorkspaceRoot: workspace, Repos: repos}

	err := s.SyncRepo(context.Background(), 0, repos[0])
	if err == nil || !strings.Contains(err.Error(), "writing completion marker") {
		t.Fatalf("got %v, want the \"writing completion marker\" wrap", err)
	}
}
