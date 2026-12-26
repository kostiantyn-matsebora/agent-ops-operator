package domain

// IsHumanInitiated reports whether a conversation exists because a PERSON asked
// for it — an addressed `/<pipeline> <task>` command (no signal at all) or a
// bare chat message (a signal carrying the chat lane's own label) — as opposed
// to an alert, a job or any other machine signal.
//
// A Coordinator's close uses it to refuse ever auto-closing a person's own
// request under the widened Coordinator-owner reach: the self-heal reaper may
// close a sibling root it finds healed, but never one somebody is still waiting
// on an answer to. A mechanical guarantee rather than a prompt instruction, on
// purpose.
func IsHumanInitiated(origin Origin) bool {
	return origin != OriginMachineSignal
}

// Origin is what started a conversation, as far as the close rule cares.
type Origin int

const (
	// OriginAddressed: no signal at all — an addressed `/<pipeline> <task>`.
	OriginAddressed Origin = iota
	// OriginChatSignal: a bare chat message, a signal carrying the chat lane's
	// own label.
	OriginChatSignal
	// OriginMachineSignal: an alert, a job or any other machine signal.
	OriginMachineSignal
)

// IsOpenSiblingRoot reports whether c is an open, uncaused root of the acting
// Coordinator other than the caller's own.
func IsOpenSiblingRoot(c Link, closed bool, scope Acting) bool {
	if c.Caused {
		return false // a member — never an uncaused root, whatever it carries
	}
	if c.CoordinatorRef == "" || c.CoordinatorRef != scope.Name {
		return false // not this Coordinator's own root
	}
	if c.Name == scope.RootName {
		return false // the caller's own root
	}
	return !closed
}

// IsOwnCoordinatorSiblingRoot is `close`'s WIDENED bound: a caller that
// resolves to a Coordinator may close any uncaused root of that SAME
// Coordinator, other than its own ancestor root — never a member, however
// shallow (the ordinary one-hop bound owns that case), and never a root of a
// different Coordinator. Openness is the caller's to check.
func IsOwnCoordinatorSiblingRoot(target Link, scope Acting) bool {
	if target.Caused || target.CoordinatorRef == "" {
		return false
	}
	if scope.Name == "" || target.CoordinatorRef != scope.Name {
		return false // no Coordinator to act for, or a different Coordinator's root
	}
	return target.Name != scope.RootName
}

// IsDirectMember reports whether target was caused by exactly callerID: ONE hop
// — a deeper descendant is out of scope, and reaching one means asking the
// direct member to close it, whose own close cascades in turn.
func IsDirectMember(target Link, callerID string) bool {
	return target.Caused && target.ParentID == callerID
}

// IsLiveMemberOf reports whether m is a direct, not-yet-closed member of
// parentID. The listing that produced m is an index and an index is a hint; the
// field is the fact.
func IsLiveMemberOf(m Link, closed bool, parentID string) bool {
	return !closed && m.Caused && m.ParentID == parentID
}

// DirectMemberEntries lists the `agents[]` entry names of rootID's own DIRECT
// members only — one hop, never a grandchild — deduplicated so an entry
// reattached to more than once (or re-invoked after its first member closed) is
// named once. The reaper re-invokes exactly these entries to re-check them.
func DirectMemberEntries(rootID string, candidates []Link) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range candidates {
		if !m.Caused || m.ParentID != rootID || seen[m.Entry] {
			continue
		}
		seen[m.Entry] = true
		out = append(out, m.Entry)
	}
	return out
}

// RefusesSelfClose reports whether a close the caller aims at ITSELF is refused:
// a person's own uncaused root is closed by that person (/close), a cascade from
// it, or an operator — never by the Coordinator's own verb, however finished it
// thinks the answer is.
func RefusesSelfClose(caller Link, callerHuman bool) bool {
	return !caller.Caused && callerHuman
}
