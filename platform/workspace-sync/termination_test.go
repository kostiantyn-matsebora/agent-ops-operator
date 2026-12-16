package main

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedactorRemovesEveryKnownSecret(t *testing.T) {
	red := newRedactor(map[int]string{0: "tok-abc", 1: "key-xyz"})
	got := red.redact("clone failed with tok-abc and also key-xyz in the log")
	if strings.Contains(got, "tok-abc") || strings.Contains(got, "key-xyz") {
		t.Fatalf("secret survived redaction: %q", got)
	}
}

func TestRedactorOnNilCredsIsANoOp(t *testing.T) {
	red := newRedactor(nil)
	if got := red.redact("nothing secret here"); got != "nothing secret here" {
		t.Fatalf("got %q", got)
	}
}

// newRedactor skips a blank credential value (a position with no secret set)
// and collapses a value repeated across two positions to one entry -- either
// way, the built redactor still removes the value exactly once.
func TestNewRedactorSkipsEmptyAndDuplicateValues(t *testing.T) {
	red := newRedactor(map[int]string{0: "", 1: "shared-secret", 2: "shared-secret"})
	if len(red.secrets) != 1 {
		t.Fatalf("expected the blank value skipped and the duplicate collapsed to one entry, got %v", red.secrets)
	}
	got := red.redact("clone failed: shared-secret rejected")
	if strings.Contains(got, "shared-secret") {
		t.Fatalf("secret survived redaction: %q", got)
	}
}

// redact on a nil *redactor (never built, e.g. a termination path reached
// before newRedactor ran) is a no-op rather than a panic.
func TestRedactOnNilReceiverIsANoOp(t *testing.T) {
	var red *redactor
	if got := red.redact("nothing secret here"); got != "nothing secret here" {
		t.Fatalf("got %q", got)
	}
}

// TestFailedCloneNeverLeaksTheTokenToTheTerminationMessage is task 3.6's
// required test: a fake token is planted in the environment, a clone is
// forced to fail, and the token must appear in neither the termination
// message nor the error this process would otherwise log.
func TestFailedCloneNeverLeaksTheTokenToTheTerminationMessage(t *testing.T) {
	const token = "super-secret-planted-token"
	workspace := t.TempDir()
	// A URL that cannot possibly succeed: no such local path, so the
	// failure is immediate and needs no network.
	badURL := fileURL(t, filepath.Join(t.TempDir(), "does-not-exist"))
	repos := []RepoEntry{{Name: "app", URL: badURL, Ref: "main", Auth: RepoAuth{Type: "https"}}}
	creds := map[int]string{0: token}
	red := newRedactor(creds)

	err := syncAll(context.Background(), workspace, repos, nil, creds)
	if err == nil {
		t.Fatal("expected the clone to fail")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("the raw error must not be trusted un-redacted, got %q", err.Error())
	}

	msg := red.redact(err.Error())
	if strings.Contains(msg, token) {
		t.Fatalf("the redacted message still contains the token: %q", msg)
	}
	if !strings.Contains(msg, "app") {
		t.Fatalf("the message should name the repository, got %q", msg)
	}

	logPath := filepath.Join(t.TempDir(), "termination-log")
	t.Setenv(terminationLogPathEnv, logPath)
	writeTerminationMessage(msg)
	written, rerr := os.ReadFile(logPath)
	if rerr != nil {
		t.Fatalf("reading termination log: %v", rerr)
	}
	if strings.Contains(string(written), token) {
		t.Fatalf("the termination message file contains the token: %q", written)
	}
}

// terminationLogPath falls back to the kubelet's own default path when the
// test-only override is unset -- production never sets it.
func TestTerminationLogPathDefaultsWhenEnvUnset(t *testing.T) {
	os.Unsetenv(terminationLogPathEnv)
	if got := terminationLogPath(); got != defaultTerminationLogPath {
		t.Fatalf("got %q, want the default %q", got, defaultTerminationLogPath)
	}
}

// writeTerminationMessage is best-effort: a write that fails (the target
// path is a directory, not a file) must log the failure rather than panic
// or otherwise change this process's own exit behavior.
func TestWriteTerminationMessageLogsRatherThanFailsWhenTheWriteErrors(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(terminationLogPathEnv, dir) // a directory: os.WriteFile must fail here
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	writeTerminationMessage("whatever this message is must not panic")

	if !strings.Contains(buf.String(), "could not write termination message") {
		t.Fatalf("expected the write failure to be logged, got %q", buf.String())
	}
}

func TestWriteTerminationMessageTruncatesOversizeMessages(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "termination-log")
	t.Setenv(terminationLogPathEnv, logPath)
	writeTerminationMessage(strings.Repeat("x", maxTerminationMessage+500))
	written := mustReadFile(t, logPath)
	if len(written) != maxTerminationMessage {
		t.Fatalf("got %d bytes, want %d", len(written), maxTerminationMessage)
	}
}
