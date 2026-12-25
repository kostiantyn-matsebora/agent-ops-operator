package conversationtask

import (
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// async-command-bus design D-7, task 5.3: CascadeOrder is pure — no client,
// no bus — so the deepest-first/root-last ordering is tested directly,
// exactly as httpapi's own TestDeleteCascadeOrderIsDeepestFirstRootLast
// pinned deleteCascadeOrder before it became a one-line delegate to this
// function.
func TestCascadeOrderIsDeepestFirstRootLast(t *testing.T) {
	// CausedBy.Parent holds the parent's ID (conversation-identity Decision
	// 6), and this pure-ordering test does not care whether ID and Name
	// differ — the trivial convention, ID == Name, so "mid"/"root" below
	// read as both at once.
	descendants := []state.ConversationRecord{
		{ID: "grandchild", Name: "grandchild", CausedBy: &state.Provenance{Parent: "mid"}},
		{ID: "mid", Name: "mid", CausedBy: &state.Provenance{Parent: "root"}},
		{ID: "other-grandchild", Name: "other-grandchild", CausedBy: &state.Provenance{Parent: "mid"}},
	}
	got := CascadeOrder("root", "root", descendants)
	if len(got) != 4 || got[len(got)-1] != "root" {
		t.Fatalf("want 4 names ending with root, got %v", got)
	}
	pos := map[string]int{}
	for i, n := range got {
		pos[n] = i
	}
	if pos["grandchild"] >= pos["mid"] || pos["other-grandchild"] >= pos["mid"] {
		t.Fatalf("a child must precede its own parent, got %v", got)
	}
	if pos["mid"] >= pos["root"] {
		t.Fatalf("root must be last, got %v", got)
	}
}

// CloseMemberCommands builds one CascadeMember command per LIVE descendant,
// deepest-first, excluding rootName itself — the caller supplies its own
// final command for rootName.
func TestCloseMemberCommandsOrdersMembersBeforeTheRootAndSharesItsKey(t *testing.T) {
	descendants := []state.ConversationRecord{
		{ID: "mid", Name: "mid", CausedBy: &state.Provenance{Parent: "root"}},
		{ID: "leaf", Name: "leaf", CausedBy: &state.Provenance{Parent: "mid"}},
	}
	cmds := CloseMemberCommands("root", "root", "because", descendants)
	if len(cmds) != 2 {
		t.Fatalf("want one command per descendant (2), got %d", len(cmds))
	}
	names := make([]string, len(cmds))
	for i, c := range cmds {
		if got := orSelf(c.Root, c.Conversation); got != "root" {
			t.Fatalf("every cascade command must share the root's own name as ordering key, got %q", got)
		}
		if !c.CascadeMember || c.Reason != "because" {
			t.Fatalf("want a CascadeMember close carrying the cascade's reason verbatim, got %+v", c)
		}
		if want := "close-member:" + c.Conversation; c.IdempotencyKey() != want {
			t.Fatalf("dedup id = %q, want %q", c.IdempotencyKey(), want)
		}
		names[i] = c.Conversation
	}
	if names[0] != "leaf" || names[1] != "mid" {
		t.Fatalf("leaf must precede its own parent mid, got %v", names)
	}
}

// An already-Closed descendant gets no command — CloseConversationReason is
// idempotent on one anyway, but a task that can only ever no-op earns
// nothing on /state/tasks.
func TestCloseMemberCommandsSkipsAnAlreadyClosedDescendant(t *testing.T) {
	descendants := []state.ConversationRecord{
		{ID: "closed-already", Name: "closed-already", CausedBy: &state.Provenance{Parent: "root"}, Phase: state.PhaseClosed},
		{ID: "still-open", Name: "still-open", CausedBy: &state.Provenance{Parent: "root"}},
	}
	cmds := CloseMemberCommands("root", "root", "", descendants)
	if len(cmds) != 1 || cmds[0].Conversation != "still-open" {
		t.Fatalf("want a command only for the still-open descendant, got %+v", cmds)
	}
}

// rootName itself never gets a CascadeMember command from this function — the
// caller's own top-level command occupies that slot.
func TestCloseMemberCommandsExcludesTheRootItself(t *testing.T) {
	descendants := []state.ConversationRecord{{ID: "root", Name: "root"}}
	if cmds := CloseMemberCommands("root", "root", "", descendants); len(cmds) != 0 {
		t.Fatalf("want no command for the root itself, got %d", len(cmds))
	}
}

// CloseCascade appends the caller's own final command LAST, after every
// member, so the whole subtree closes before the root's own recursive call
// re-checks it.
func TestCloseCascadePutsTheFinalCommandAfterEveryMember(t *testing.T) {
	descendants := []state.ConversationRecord{
		{ID: "mid", Name: "mid", CausedBy: &state.Provenance{Parent: "root"}},
		{ID: "leaf", Name: "leaf", CausedBy: &state.Provenance{Parent: "mid"}},
	}
	final := CloseCommand{Conversation: "root", CloseKind: CloseAuto}
	batch := CloseCascade("root", "root", "", descendants, final)
	if len(batch) != 3 {
		t.Fatalf("want 2 members + the final command, got %d", len(batch))
	}
	if got, ok := batch[2].(CloseCommand); !ok || got != final {
		t.Fatalf("the final command must come last and unchanged, got %+v", batch[2])
	}
	if first := batch[0].(CloseCommand); first.Conversation != "leaf" || !first.CascadeMember {
		t.Fatalf("the deepest member must come first, got %+v", first)
	}
}

// A decoy whose CausedBy.Parent names an ID from a PREVIOUS life of the
// root's own name (conversation-identity Decision 6: a deleted parent's old
// ID must never resolve to a same-named NEW conversation) is excluded from
// the order entirely — nameOf only ever maps the CURRENT rootID and the
// descendants actually passed in, so a stale ID that happens to collide
// with no live record's ID is simply unknown, never silently reattributed
// to the new root by matching on name instead.
func TestCascadeOrderExcludesADecoyNamingAStaleParentID(t *testing.T) {
	descendants := []state.ConversationRecord{
		{ID: "live-child", Name: "live-child", CausedBy: &state.Provenance{Parent: "root-new-id"}},
		{ID: "decoy", Name: "decoy", CausedBy: &state.Provenance{Parent: "root-old-id"}},
	}
	got := CascadeOrder("root-new-id", "root", descendants)
	if len(got) != 2 || got[0] != "live-child" || got[1] != "root" {
		t.Fatalf("want only the live child ordered under the new root, the decoy excluded entirely, got %v", got)
	}
}
