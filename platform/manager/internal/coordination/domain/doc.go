// Package domain holds the coordination module's rules and nothing that
// touches the world: the causedBy walk that resolves which Coordinator a
// caller acts for and refuses a cycle (no depth limit, only a repeat), the
// per-level budgets (maxAgents and maxParallelMembers, enforced on the
// Coordinator-root conversation alone), the scope of a close, and the
// root/member/escalate semantics. It reads plain values — a Link is a
// conversation as the rules see it — so a handler maps a state record at its
// edge and the rules run with no cluster and no store.
package domain
