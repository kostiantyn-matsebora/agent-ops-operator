// Cascade ordering (async-command-bus design D-7, task 5.3): the one place
// a causedBy subtree's flat descendant list becomes an ORDERED batch of
// typed commands — deepest-first, the root last, every one
// sharing the root's own name as ordering key. internal/httpapi (delete, task 5.10;
// every close-shaped verb, task 5.3) and internal/controller (the idle
// timer's auto-close, the deadline budget edge) both need this exact
// ordering over a list chat.Router.Descendants already resolved, so it
// lives here rather than in either producer package — the same "both
// depend inward on this one" reason the commands themselves do (see this
// package's own doc comment).
package conversationtask

import (
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// CascadeOrder turns a flat descendant list into deepest-first post-order,
// rootName last — a child's own children are visited (and so ordered)
// before it, and rootName is visited only once every other name has been.
//
// rootID is the root's own ID: CausedBy.Parent holds a conversation's ID,
// not its Name (conversation-identity Decision 6), so the parent/child
// relation is built keyed on ID and translated back to the Name every
// caller (a cascade task's Conversation field, a delete request) actually
// needs. Built from CausedBy.Parent alone (an index the caller resolved the
// list against, such as state.ByCausedBy, is a hint, never trusted twice
// here). The algorithm httpapi's own deleteCascadeOrder first walked for
// delete (task 5.10), lifted here so the close cascade (task 5.3) does not
// reimplement it.
func CascadeOrder(rootID, rootName string, descendants []state.ConversationRecord) []string {
	nameOf := map[string]string{rootID: rootName}
	for i := range descendants {
		nameOf[descendants[i].ID] = descendants[i].Name
	}
	children := map[string][]string{}
	for i := range descendants {
		d := &descendants[i]
		if d.CausedBy == nil {
			continue
		}
		parentName, known := nameOf[d.CausedBy.Parent]
		if !known {
			continue // a parent outside this resolved subtree — not rootID's own descendant
		}
		children[parentName] = append(children[parentName], d.Name)
	}
	var out []string
	var visit func(name string)
	visit = func(name string) {
		for _, child := range children[name] {
			visit(child)
		}
		out = append(out, name)
	}
	visit(rootName)
	return out
}

// CloseMemberCommands builds one CascadeMember-flagged CloseCommand per LIVE
// descendant of rootName, in CascadeOrder, EXCLUDING rootName itself — the
// caller supplies its own final command for rootName, since manual, auto,
// budget-exceeded and coordinated close all need a different one (design
// D-7: "the ancestor re-checks its descendants at run time" — that re-check
// is each top-level verb's own already-existing recursive Router call,
// reused unchanged as the final command, never reimplemented here). Every
// command shares rootName as its ordering key (Root), so the whole subtree
// serialises on one lane ahead of that final command.
//
// An already-Closed descendant gets no command: CloseConversationReason is
// idempotent on one anyway, but a task that can only ever no-op is a
// /state/tasks entry with nothing to show for itself.
func CloseMemberCommands(rootID, rootName, reason string, descendants []state.ConversationRecord) []CloseCommand {
	names := CascadeOrder(rootID, rootName, descendants)
	live := make(map[string]bool, len(descendants))
	for i := range descendants {
		if descendants[i].Phase != state.PhaseClosed {
			live[descendants[i].Name] = true
		}
	}
	cmds := make([]CloseCommand, 0, len(names))
	for _, name := range names {
		if name == rootName || !live[name] {
			continue
		}
		cmds = append(cmds, CloseCommand{Conversation: name, Root: rootName, CascadeMember: true, Reason: reason})
	}
	return cmds
}

// CloseCascade is the whole ordered batch a close-shaped verb posts: every
// live member, deepest-first, then final — the verb's own top-level command —
// last. The batch is mixed-type, so it is []any: command.PostBatch routes each
// element by its own type.
func CloseCascade(rootID, rootName, reason string, descendants []state.ConversationRecord, final any) []any {
	members := CloseMemberCommands(rootID, rootName, reason, descendants)
	batch := make([]any, 0, len(members)+1)
	for _, m := range members {
		batch = append(batch, m)
	}
	return append(batch, final)
}
