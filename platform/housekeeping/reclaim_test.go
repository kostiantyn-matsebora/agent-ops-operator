package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/stateclient"
)

// stubLister lets a test create a conversation BETWEEN the disk scan and the
// listing — the race the workspace ordering exists to eliminate.
type stubLister struct {
	convs   []stateclient.Conversation
	onList  func()
	listErr error
}

func (s *stubLister) ListConversations(context.Context) ([]stateclient.Conversation, error) {
	if s.onList != nil {
		s.onList()
	}
	return s.convs, s.listErr
}

func mkDirs(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, n := range names {
		if err := os.MkdirAll(filepath.Join(root, n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func mkSession(t *testing.T, root, id string, age time.Duration) {
	t.Helper()
	p := filepath.Join(root, id+".jsonl")
	if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(p, when, when); err != nil {
		t.Fatal(err)
	}
}

func dirExists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	return err == nil
}

// A deleted conversation's directory is what this job is FOR.
//
// A workspace directory is named for the conversation's ID
// (conversation-identity Decision 1/7), so "conv-live" below stands in for
// an ID, not a display Name — ID == Name is this test's own trivial,
// legitimate case; TestRecreatedNameDoesNotProtectTheOldDirectory below is
// the one that cares about the two differing.
func TestOrphanWorkspaceIsReclaimed(t *testing.T) {
	root := t.TempDir()
	mkDirs(t, root, "conv-live", "conv-gone")
	lister := &stubLister{convs: []stateclient.Conversation{{Name: "conv-live", ID: "conv-live"}}}

	rep, err := ReclaimWorkspaces(context.Background(), root, lister, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Removed) != 1 || rep.Removed[0] != "conv-gone" {
		t.Fatalf("want conv-gone reclaimed, got %+v", rep.Removed)
	}
	if !dirExists(t, filepath.Join(root, "conv-live")) {
		t.Fatal("a live conversation's workspace must survive")
	}
	if dirExists(t, filepath.Join(root, "conv-gone")) {
		t.Fatal("the orphan was not removed")
	}
}

// D8: a shared directory stays live while a sharing member exists, even
// after the owner conversation that created it is deleted. The owner's own
// ID ("owner-gone") never appears in the listing, so it would be
// mistaken for an orphan under the old ID-only rule — "member-live"'s
// OwnerID is what must keep it alive instead.
func TestOwnerDeletedMemberLiveKeepsTheDirectory(t *testing.T) {
	root := t.TempDir()
	mkDirs(t, root, "owner-gone")
	lister := &stubLister{convs: []stateclient.Conversation{
		{Name: "member", ID: "member-live", OwnerID: "owner-gone"},
	}}

	rep, err := ReclaimWorkspaces(context.Background(), root, lister, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Removed) != 0 {
		t.Fatalf("a deleted owner's directory must survive a live sharing member: %+v", rep.Removed)
	}
	if !dirExists(t, filepath.Join(root, "owner-gone")) {
		t.Fatal("the shared directory must survive while the member mounts it")
	}
}

// The reverse of the above: once the member is gone too, nothing records
// the owner's ID any more and the directory is reclaimed like any other
// orphan.
func TestOwnerAndEveryMemberGoneFreesTheDirectory(t *testing.T) {
	root := t.TempDir()
	mkDirs(t, root, "owner-gone")
	lister := &stubLister{convs: []stateclient.Conversation{{Name: "unrelated", ID: "something-else"}}}

	rep, err := ReclaimWorkspaces(context.Background(), root, lister, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Removed) != 1 || rep.Removed[0] != "owner-gone" {
		t.Fatalf("want owner-gone reclaimed once no conversation carries or owns it, got %+v", rep.Removed)
	}
}

// A deleted conversation's directory is named for its OWN ID — a later,
// unrelated conversation created under the SAME display Name must never
// protect it: the new conversation's live record carries a DIFFERENT ID,
// so it leaves the old directory's ID entirely unmatched, exactly as if no
// conversation of that name had ever existed. Matching on Name instead
// (the pre-conversation-identity behaviour) would have kept this directory
// forever, under cover of a name both conversations happen to share.
func TestRecreatedNameDoesNotProtectTheOldDirectory(t *testing.T) {
	root := t.TempDir()
	mkDirs(t, root, "old-life-id", "new-life-id")
	lister := &stubLister{convs: []stateclient.Conversation{{Name: "reused-name", ID: "new-life-id"}}}

	rep, err := ReclaimWorkspaces(context.Background(), root, lister, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Removed) != 1 || rep.Removed[0] != "old-life-id" {
		t.Fatalf("want only the old life's directory reclaimed, got %+v", rep.Removed)
	}
	if !dirExists(t, filepath.Join(root, "new-life-id")) {
		t.Fatal("the new life's own workspace must survive")
	}
	if dirExists(t, filepath.Join(root, "old-life-id")) {
		t.Fatal("a reused name must not protect the old life's directory")
	}
}

// THE ordering test. A conversation created after the scan but before the
// listing must never be reclaimed — its directory exists, but the listing that
// decides is taken later, so it is seen.
func TestConversationCreatedMidScanIsNeverReclaimed(t *testing.T) {
	root := t.TempDir()
	mkDirs(t, root, "conv-racing")
	lister := &stubLister{}
	// The conversation appears only when the listing happens — i.e. strictly
	// after the directory scan.
	lister.onList = func() {
		lister.convs = []stateclient.Conversation{{Name: "conv-racing", ID: "conv-racing"}}
	}

	rep, err := ReclaimWorkspaces(context.Background(), root, lister, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Removed) != 0 {
		t.Fatalf("a conversation created mid-scan must survive, removed %+v", rep.Removed)
	}
	if !dirExists(t, filepath.Join(root, "conv-racing")) {
		t.Fatal("the racing conversation lost its workspace")
	}
}

// D8, and the one a future "optimisation" would break: the listing is
// PHASE-BLIND, so a closed conversation is protected by the ordinary rule.
// Nothing here knows what a phase is — which is exactly the point.
func TestClosedConversationKeepsItsWorkspaceAndTranscripts(t *testing.T) {
	wsRoot, sessRoot := t.TempDir(), t.TempDir()
	mkDirs(t, wsRoot, "conv-closed")
	mkSession(t, sessRoot, "ctx-closed", 30*24*time.Hour) // long past any grace

	// A CLOSED conversation still has a CR and still carries its context
	// handle. The lister returns it exactly as it returns a live one.
	lister := &stubLister{convs: []stateclient.Conversation{{Name: "conv-closed", ID: "conv-closed", ContextID: "ctx-closed"}}}

	wsRep, err := ReclaimWorkspaces(context.Background(), wsRoot, lister, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(wsRep.Removed) != 0 {
		t.Fatalf("a closed conversation's workspace must survive: %+v", wsRep.Removed)
	}
	sessRep, err := ReclaimSessions(context.Background(), sessRoot, lister,
		Options{SessionGrace: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessRep.Removed) != 0 {
		t.Fatalf("a closed conversation's transcripts must survive: %+v", sessRep.Removed)
	}
}

// A transcript for a run IN FLIGHT is unreferenced — the context handle is
// written by /work/done, after the file exists — so only the grace period
// protects it. This is why the ordering argument cannot be reused here.
func TestTranscriptFromARunInFlightIsKept(t *testing.T) {
	root := t.TempDir()
	mkSession(t, root, "ctx-in-flight", time.Minute)
	lister := &stubLister{convs: []stateclient.Conversation{{Name: "conv-1"}}} // no handle yet

	rep, err := ReclaimSessions(context.Background(), root, lister,
		Options{SessionGrace: 7 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Removed) != 0 {
		t.Fatalf("an in-flight transcript must be kept: %+v", rep.Removed)
	}
}

func TestOldUnreferencedTranscriptIsReclaimed(t *testing.T) {
	root := t.TempDir()
	mkSession(t, root, "ctx-abandoned", 30*24*time.Hour)
	mkSession(t, root, "ctx-referenced", 30*24*time.Hour)
	lister := &stubLister{convs: []stateclient.Conversation{{Name: "c", ContextID: "ctx-referenced"}}}

	rep, err := ReclaimSessions(context.Background(), root, lister,
		Options{SessionGrace: 7 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Removed) != 1 || rep.Removed[0] != "ctx-abandoned.jsonl" {
		t.Fatalf("want only the abandoned transcript reclaimed: %+v", rep.Removed)
	}
}

// The retired sessionId spelling still references a transcript. Missing it
// would make an older manager's conversations lose their history.
func TestRetiredSessionIDSpellingStillReferences(t *testing.T) {
	root := t.TempDir()
	mkSession(t, root, "ctx-old-spelling", 30*24*time.Hour)
	lister := &stubLister{convs: []stateclient.Conversation{{Name: "c", ContextID: "ctx-old-spelling"}}}

	rep, err := ReclaimSessions(context.Background(), root, lister, Options{SessionGrace: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Removed) != 0 {
		t.Fatalf("a handle read from the retired spelling must still protect: %+v", rep.Removed)
	}
}

// #566: a workingDir-selected repository keys its transcripts under a
// -workspace-<name> sibling of the projects root, and a single repository under
// -workspace. The sweep must scan every such sibling, reclaim an abandoned
// transcript inside it and keep a referenced one — the same rule as the root,
// one directory down. A non-transcript entry is skipped, not reclaimed.
func TestMultiRepoSiblingTranscriptsAreSwept(t *testing.T) {
	root := t.TempDir()
	mkDirs(t, root, "-workspace", "-workspace-repo1")
	mkSession(t, filepath.Join(root, "-workspace"), "ctx-single-abandoned", 30*24*time.Hour)
	mkSession(t, filepath.Join(root, "-workspace-repo1"), "ctx-abandoned", 30*24*time.Hour)
	mkSession(t, filepath.Join(root, "-workspace-repo1"), "ctx-referenced", 30*24*time.Hour)
	if err := os.WriteFile(filepath.Join(root, "-workspace-repo1", "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	lister := &stubLister{convs: []stateclient.Conversation{{Name: "c", ContextID: "ctx-referenced"}}}

	rep, err := ReclaimSessions(context.Background(), root, lister,
		Options{SessionGrace: 7 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-workspace-repo1/ctx-abandoned.jsonl", "-workspace/ctx-single-abandoned.jsonl"}
	if len(rep.Removed) != 2 || rep.Removed[0] != want[0] || rep.Removed[1] != want[1] {
		t.Fatalf("want both abandoned sibling transcripts reclaimed in name order, got %+v", rep.Removed)
	}
	if !dirExists(t, filepath.Join(root, "-workspace-repo1", "ctx-referenced.jsonl")) {
		t.Fatal("a referenced sibling transcript must survive")
	}
	if !dirExists(t, filepath.Join(root, "-workspace-repo1", "notes.txt")) {
		t.Fatal("a non-transcript entry is not ours to remove")
	}
	if rep.Scanned != 3 {
		t.Fatalf("only the three transcripts are candidates, scanned=%d", rep.Scanned)
	}
	if rep.BytesFreed == 0 {
		t.Fatal("reclaiming two transcripts must report bytes freed")
	}
}

func TestDryRunRemovesNothing(t *testing.T) {
	wsRoot := t.TempDir()
	mkDirs(t, wsRoot, "conv-gone")
	lister := &stubLister{}

	rep, err := ReclaimWorkspaces(context.Background(), wsRoot, lister, Options{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Removed) != 1 {
		t.Fatalf("dry run must still REPORT what it would remove: %+v", rep)
	}
	if !dirExists(t, filepath.Join(wsRoot, "conv-gone")) {
		t.Fatal("dry run deleted something")
	}
	if !rep.DryRun {
		t.Error("the report must say it was a dry run")
	}
}

// The first run on an established install is the dangerous one.
func TestPerRunBoundIsHonoredAndReported(t *testing.T) {
	root := t.TempDir()
	mkDirs(t, root, "a", "b", "c", "d")
	lister := &stubLister{}

	rep, err := ReclaimWorkspaces(context.Background(), root, lister, Options{MaxDeletions: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Removed) != 2 {
		t.Fatalf("the bound must cap one run: %+v", rep.Removed)
	}
	if rep.Skipped != 2 {
		t.Fatalf("what was withheld must be reported, got %d", rep.Skipped)
	}
	// deterministic order, so a bounded run makes progress rather than
	// revisiting the same two every time
	if rep.Removed[0] != "a" || rep.Removed[1] != "b" {
		t.Fatalf("bounded runs must proceed in a stable order: %+v", rep.Removed)
	}
}

// A listing that fails must reclaim NOTHING: without it, every directory looks
// like an orphan.
func TestAFailedListingReclaimsNothing(t *testing.T) {
	root := t.TempDir()
	mkDirs(t, root, "conv-1", "conv-2")
	lister := &stubLister{listErr: context.DeadlineExceeded}

	rep, err := ReclaimWorkspaces(context.Background(), root, lister, Options{})
	if err == nil {
		t.Fatal("a failed listing must be an error, not an empty world")
	}
	if len(rep.Removed) != 0 || !dirExists(t, filepath.Join(root, "conv-1")) {
		t.Fatal("nothing may be removed when the listing failed")
	}
}

func TestMissingRootIsNotAnError(t *testing.T) {
	rep, err := ReclaimWorkspaces(context.Background(), filepath.Join(t.TempDir(), "nope"),
		&stubLister{}, Options{})
	if err != nil {
		t.Fatalf("an unmounted claim is a configuration, not a failure: %v", err)
	}
	if rep.Scanned != 0 || len(rep.Removed) != 0 {
		t.Fatalf("nothing to do: %+v", rep)
	}
}

// A real volume is not an empty directory. Longhorn (ext4) puts `lost+found` at
// the root, and the first live run of this job would have deleted it as an
// orphan — no Conversation is called that, so nothing in the listing matched.
//
// The rule is "we only remove what we could have created": a directory whose
// name is not a valid Kubernetes object name was not made by a subPath mount.
func TestFilesystemEntriesAreNotOrphans(t *testing.T) {
	root := t.TempDir()
	mkDirs(t, root, "lost+found", ".snapshot", "conv-gone", "UPPERCASE")
	lister := &stubLister{}

	rep, err := ReclaimWorkspaces(context.Background(), root, lister, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Removed) != 1 || rep.Removed[0] != "conv-gone" {
		t.Fatalf("only a plausible conversation directory may be reclaimed: %+v", rep.Removed)
	}
	for _, keep := range []string{"lost+found", ".snapshot", "UPPERCASE"} {
		if !dirExists(t, filepath.Join(root, keep)) {
			t.Errorf("%s is not ours and must survive", keep)
		}
	}
	// and it is not even SCANNED, so it cannot show up in a dry run's report
	// as something the job intends to remove
	if rep.Scanned != 1 {
		t.Errorf("filesystem entries must not be counted as candidates, scanned=%d", rep.Scanned)
	}
}

func TestCouldBeConversation(t *testing.T) {
	for name, want := range map[string]bool{
		"task-8kjc6":  true,
		"alert-2wfc8": true,
		"a.b-c9":      true,
		"lost+found":  false,
		".snapshot":   false,
		"Upper":       false,
		"has space":   false,
		"":            false,
	} {
		if got := couldBeConversation(name); got != want {
			t.Errorf("couldBeConversation(%q) = %v, want %v", name, got, want)
		}
	}
}
