package state

import (
	"context"
	"fmt"
)

// maxSubtreeHops bounds a causedBy walk. The ordinary budgets already keep a
// live chain finite, so a walk this long means a malformed graph, not a deep
// tree.
const maxSubtreeHops = 1000

// ConversationByID resolves a conversation by its own backend-minted ID
// (ByID), never by Get-by-name — the one lookup every stored cross-reference
// (causedBy.Parent) resolves through. ErrNotFound when no live record carries
// id.
func ConversationByID(ctx context.Context, c Collection[ConversationRecord], id string) (*ConversationRecord, error) {
	list, err := c.List(ctx, ByID, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return &list[0], nil
}

// Descendants lists every conversation in rootID's own subtree, at any depth,
// DOWNWARD only — never the root's ancestors or their other branches. BFS by
// ByCausedBy, each hit verified against the CausedBy field itself: the index is
// a hint, the field is the fact. Bounded defensively against a malformed
// causedBy graph.
//
// rootID is the root's ID, not its Name: CausedBy.Parent holds the ID, so a
// deleted root's subtree is never adopted by a new conversation created under
// its old Name. An empty rootID (an unresolved or already-gone root) returns no
// descendants — ByCausedBy never indexes an empty Parent.
func Descendants(ctx context.Context, c Collection[ConversationRecord], rootID string) ([]ConversationRecord, error) {
	var out []ConversationRecord
	seen := map[string]bool{rootID: true}
	frontier := []string{rootID}
	for i := 0; i < maxSubtreeHops && len(frontier) > 0; i++ {
		var next []string
		for _, parent := range frontier {
			members, err := unseenMembers(ctx, c, parent, seen)
			if err != nil {
				return nil, err
			}
			for j := range members {
				out = append(out, members[j])
				next = append(next, members[j].ID)
			}
		}
		frontier = next
	}
	return out, nil
}

// unseenMembers lists the direct members of parent not yet visited, marking
// each visited. Each hit is verified against the CausedBy field itself.
func unseenMembers(ctx context.Context, c Collection[ConversationRecord], parent string, seen map[string]bool) ([]ConversationRecord, error) {
	members, err := c.List(ctx, ByCausedBy, parent)
	if err != nil {
		return nil, fmt.Errorf("list the members of %s: %w", parent, err)
	}
	var out []ConversationRecord
	for j := range members {
		m := members[j]
		if m.CausedBy == nil || m.CausedBy.Parent != parent || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		out = append(out, m)
	}
	return out, nil
}
