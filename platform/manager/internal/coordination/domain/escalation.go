package domain

// MaxEscalationMessage bounds the digest recorded on an escalated root.
const MaxEscalationMessage = 2000

// InvokeInitiationID is a member's correlation id, minted by the invoke that
// opens it: the sender of the work owns the id, so it is never computed by the
// manager from anything else. Scoped to (parent, entry) by construction, so a
// different entry or a different caller never collides on it.
func InvokeInitiationID(entry string) string { return "invoke:" + entry }

// EscalationKind is what an escalation does for the conversation it names.
type EscalationKind int

const (
	// EscalateToPerson: an uncaused root hands the thread to a person — its
	// channels are already bound — and closes nothing.
	EscalateToPerson EscalationKind = iota
	// EscalateToParent: a caused member closes itself, with its subtree, and
	// bubbles the message to its own parent as an ordinary member result,
	// one hop at a time until a call reaches the uncaused root.
	EscalateToParent
)

// EscalationOf classifies an escalation by whether the conversation is caused.
func EscalationOf(caller Link) EscalationKind {
	if caller.Caused {
		return EscalateToParent
	}
	return EscalateToPerson
}

// MemberEscalationInputID is the append id of a member's escalation result.
// STABLE, not clock-based: a member escalates at most once in its lifetime, so
// its own identity is all that keeps the id unique, and unlike a timestamp it is
// IDENTICAL on a redelivery of the same call — which is what makes the
// idempotent append actually dedup. Keyed on the ID, not the name: a later
// member reusing this one's freed name must never have its own escalation
// dropped as a duplicate of this one's.
func MemberEscalationInputID(memberID string) string { return "escalate:" + memberID }

// Bounded cuts s to limit bytes.
func Bounded(s string, limit int) string {
	if len(s) > limit {
		return s[:limit]
	}
	return s
}
