package domain

import (
	"fmt"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
)

// Budget is the resource ceiling a Coordinator-root conversation carries: the
// per-level budgets are enforced on that conversation alone, never pooled up or
// down the tree. A zero ceiling is unset, not zero.
type Budget struct {
	MaxAgents          int32
	AgentsInvoked      int32
	MaxParallelMembers int32
}

// AgentsSpent reports whether the maxAgents budget has run out. A conversation
// that is not itself a Coordinator's root carries no budget and never spends.
func AgentsSpent(b *Budget) bool {
	return b != nil && b.MaxAgents > 0 && b.AgentsInvoked >= b.MaxAgents
}

// AgentsDigest is the escalation digest an exhausted maxAgents budget hands a
// person.
func AgentsDigest(b Budget) string {
	return fmt.Sprintf("budget-exceeded: maxAgents (%d) reached", b.MaxAgents)
}

// ParallelismLimit is the maxParallelMembers cap, 0 when the caller carries
// none.
func ParallelismLimit(b *Budget) int32 {
	if b == nil || b.MaxParallelMembers <= 0 {
		return 0
	}
	return b.MaxParallelMembers
}

// RefuseSpentParallelism applies the cap to a working-member count: an invoke
// that would put one more member to work than the cap allows is refused with a
// RETRYABLE error, and nothing is closed.
func RefuseSpentParallelism(limit, working int32) error {
	if working >= limit {
		return fmt.Errorf("%w (%d working, limit %d)", contract.ErrMaxParallelMembers, working, limit)
	}
	return nil
}
