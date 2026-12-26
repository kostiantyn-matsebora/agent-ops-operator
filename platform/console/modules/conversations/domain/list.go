package domain

import (
	"sort"
	"strconv"
	"strings"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

// Matches reports whether a summary passes the filter. Every set predicate must
// hold.
func Matches(f contract.Filter, s *contract.Summary) bool {
	return matchesText(f, s) && matchesChannel(f, s) && matchesFlags(f, s) && (f.MaxAge <= 0 || s.AgeSeconds <= f.MaxAge)
}

func matchesText(f contract.Filter, s *contract.Summary) bool {
	switch {
	case f.Phase != "" && !strings.EqualFold(s.Phase, f.Phase):
		return false
	case f.Pipeline != "" && s.Pipeline != f.Pipeline:
		return false
	case f.Profile != "" && s.Profile != f.Profile:
		return false
	case f.Search != "" && !strings.Contains(strings.ToLower(s.Name+" "+s.Title), strings.ToLower(f.Search)):
		return false
	}
	return true
}

func matchesChannel(f contract.Filter, s *contract.Summary) bool {
	if f.Channel == "" {
		return true
	}
	for _, t := range s.Threads {
		if t.Channel == f.Channel {
			return true
		}
	}
	return false
}

func matchesFlags(f contract.Filter, s *contract.Summary) bool {
	return (!f.Errored || s.Errored) && (!f.Unread || s.Unread) && (!f.Mine || s.Mine)
}

// isMember reports whether s was itself invoked as a causedBy member — it
// binds no console thread and no conversation-level action of its own
// (docs/console.md), and the only way to reach it is through its root's
// tree, never a sidebar count on its own. `total`/`items` still carry every
// member (ChatView.tsx's withTreeContext rebuilds the tree client-side from
// the full flat page), so this only ever excludes a member from a COUNT,
// never from the list a count is meant to describe.
func IsMember(s contract.Summary) bool {
	return s.CausedBy != nil && s.CausedBy.Parent != ""
}

// memberParent reads obj's own spec.causedBy.parent directly off cached CR
// state, never off the client — the server SHALL NOT trust the view. Returns
// "" for a root. closeOne and deleteOne use this to refuse a close/delete
// named directly against a member: it binds no console thread and no
// conversation-level action of its own (isMember's reasoning above), so the
// only correct target for either verb is the root it names.
func MemberParent(obj *kernel.Object) string {
	if causedBy := kernel.ConversationView(obj).Spec.CausedBy; causedBy != nil {
		return causedBy.Parent
	}
	return ""
}

// accumulateScopeCounts folds every row into the inbox's Open, Working,
// Mine, Errored, Closed and per-Pipeline/Coordinator badges.
//
// Every scope is an UNREAD count. Open and every scope but Closed also
// require phase≠Closed, ANDed with their own further predicate — ownership,
// error state or wiring — matching ChatView.tsx's TREE_PREDICATE exactly.
// Closed is the mirror image: unread roots with phase=Closed. A read
// conversation never inflates any of them, including Closed — the archive
// badge promises exactly the unread rows its own list highlights, same as
// every other scope.
//
// A member never counts, in any scope — isMember's own reasoning (it binds
// no console thread of its own, so a sidebar count describing "something to
// look at" can never be about one).
func AccumulateScopeCounts(scopes map[string]int, s contract.Summary) {
	if IsMember(s) || !s.Unread {
		return
	}
	if strings.EqualFold(s.Phase, "Closed") {
		scopes["closed"]++
		return
	}
	scopes["open"]++
	if strings.EqualFold(s.Phase, "Working") {
		scopes["working"]++
	}
	if s.Mine {
		scopes["mine"]++
	}
	if s.Errored {
		scopes["errored"]++
	}
	if s.Coordinator != "" {
		scopes[s.Coordinator]++
	}
	if s.Pipeline != "" {
		scopes[s.Pipeline]++
	}
}

func SortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// pageByTree returns the limit trees starting at offset, every row of each.
// A tree is a root and everything its members descend from it; trees are
// ordered by their most recently active row (rows arrive newest first), and a
// row whose parent is not known stands as its own tree. offset and limit count
// trees — the rows of one are never split across two pages.
func PageByTree(rows []contract.Summary, parents map[string]string, offset, limit int) []contract.Summary {
	rootOf := func(name string) string {
		for hop := 0; hop < 64; hop++ {
			p, ok := parents[name]
			if !ok {
				break
			}
			name = p
		}
		return name
	}
	var order []string
	trees := map[string][]contract.Summary{}
	for i := range rows {
		root := rootOf(rows[i].Name)
		if _, seen := trees[root]; !seen {
			order = append(order, root)
		}
		trees[root] = append(trees[root], rows[i])
	}
	if offset > len(order) {
		offset = len(order)
	}
	end := offset + limit
	if end > len(order) {
		end = len(order)
	}
	page := []contract.Summary{}
	for _, root := range order[offset:end] {
		page = append(page, trees[root]...)
	}
	return page
}

// conversationNamesByID maps each conversation's system ID (its UID here) to
// its name. A member's spec.causedBy.parent holds its parent's ID since
// conversation-identity, while every console surface keys a conversation by
// name.
func NamesByID(convs []*kernel.Object) map[string]string {
	ids := make(map[string]string, len(convs))
	for _, o := range convs {
		if o.Metadata.UID != "" {
			ids[o.Metadata.UID] = o.Metadata.Name
		}
	}
	return ids
}

// nameTheParent rewrites a member's causedBy.parent from the parent's ID to
// the parent's name, which is what the console's API has always carried and
// what the browser's tree, scopes and breadcrumbs resolve against. A parent
// the cache does not hold, or one already a name, is left as it was.
func NameTheParent(s *contract.Summary, ids map[string]string) {
	if s.CausedBy == nil {
		return
	}
	if name, ok := ids[s.CausedBy.Parent]; ok {
		p := *s.CausedBy
		p.Parent = name
		s.CausedBy = &p
	}
}

// attachRunCalls groups one conversation's `model.call` / `tool.call`
// activity hops by RunID and layers them onto the matching Run — the one
// place this telemetry reaches the browser as a PER-RUN diagnostic rather
// than loose hops on the activity stream. It reads the SAME events array the
// detail view already fetches for its own "events" field, never a second
// activity read.
//
// A run with no matching hops (a runtime that reported neither, or a run
// older than the activity window) keeps both fields absent — exactly the
// shape the work contract itself allows.
func AttachRunCalls(runs []kernel.Run, events []kernel.ActivityEvent) []kernel.Run {
	if len(runs) == 0 || len(events) == 0 {
		return runs
	}
	turns := map[string][]kernel.RunTurn{}
	toolCalls := map[string][]kernel.RunToolCall{}
	for i := range events {
		e := &events[i]
		if e.RunID == "" {
			continue
		}
		switch e.Kind {
		case "model.call":
			turns[e.RunID] = append(turns[e.RunID], kernel.RunTurn{
				Model: e.Data["model"], StopReason: e.Data["stopReason"],
				TokensIn: reportedCount(e.Data, "tokensIn"), TokensOut: reportedCount(e.Data, "tokensOut"),
				CacheReadTokens:     reportedCount(e.Data, "cacheReadTokens"),
				CacheCreationTokens: reportedCount(e.Data, "cacheCreationTokens"),
			})
		case "tool.call":
			toolCalls[e.RunID] = append(toolCalls[e.RunID], kernel.RunToolCall{
				Tool: e.Data["tool"], Server: e.Data["server"],
				ResultBytes: reportedCount(e.Data, "resultBytes"), DurationMs: reportedLatency(e.LatencyMs),
			})
		}
	}
	if len(turns) == 0 && len(toolCalls) == 0 {
		return runs
	}
	out := make([]kernel.Run, len(runs))
	for i := range runs {
		out[i] = runs[i]
		out[i].Turns = turns[runs[i].RunID]
		out[i].ToolCalls = toolCalls[runs[i].RunID]
	}
	return out
}

// reportedCount reads a bounded telemetry count out of an activity hop's
// string data map, or nil when the key is absent or not a clean
// non-negative integer. The manager OMITS a fact it cannot determine rather
// than reporting it as zero (docs/contracts.md: "A fact the runtime cannot
// determine is OMITTED, never sent as zero"), and a value that fails to
// parse across this boundary is treated the same way rather than trusted.
func reportedCount(data map[string]string, key string) *int64 {
	v, ok := data[key]
	if !ok {
		return nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return nil
	}
	return &n
}

// reportedLatency mirrors Edges' own treatment of an activity hop's
// LatencyMs: the wire's `omitempty` already makes zero and "not reported"
// indistinguishable, so zero reads as absent here too, consistently.
func reportedLatency(ms int64) *int64 {
	if ms <= 0 {
		return nil
	}
	return &ms
}

// coordinatorRootOf walks a conversation's causedBy chain to the uncaused
// root, mirroring the browser's own walk (tree.ts's rootNameOf) — a member
// counts toward the SAME Coordinator node its root does, since AttributeCoordinator
// only ever resolves on the root that actually carries coordinatorRef.
//
// A parent missing from byName (predates the cache, or since deleted) or a
// cycle (which the manager itself already refuses to create) stops the walk
// at the conversation last found, which is never a Coordinator's root and so
// resolves to "" — unattributed rather than guessed.
func CoordinatorRootOf(conv *kernel.Object, byName map[string]*kernel.Object) *kernel.Object {
	cur := conv
	seen := map[string]bool{}
	for {
		name := cur.Metadata.Name
		if seen[name] {
			return cur
		}
		seen[name] = true
		parentName := kernel.ConversationView(cur).Spec.CausedBy
		if parentName == nil || parentName.Parent == "" {
			return cur
		}
		parent, ok := byName[parentName.Parent]
		if !ok {
			return cur
		}
		cur = parent
	}
}
