package domain

import "time"

// ReopenNoticeText is what a reopened conversation says on every bound thread.
const ReopenNoticeText = "↩️ Conversation reopened — this thread is live again, with everything above it intact. " +
	"Reply here to continue."

// SlotKind names what a thread entry is. The order of the constants is the
// tiebreak between entries stamped the same instant: a reopen opens the
// stretch, an escalation precedes the reply of the run it happened in, and a
// run's reply precedes an input received no earlier than it finished.
type SlotKind int

// The kinds of thread entry, in their tiebreak order.
const (
	SlotReopenNotice SlotKind = iota
	SlotEscalation
	SlotRunReply
	SlotInput
)

// Slot is where one owed line of a conversation's thread sits in causal order.
type Slot struct {
	Kind SlotKind
	// At is when it happened. Undated entries (a run with no recorded finish)
	// sort after everything that has a time, which is where the reconciler
	// backstop always delivered them.
	At      time.Time
	Undated bool
}

// Before reports whether a is delivered ahead of b: dated before undated, then
// by time, then by kind.
func (a Slot) Before(b Slot) bool {
	if a.Undated != b.Undated {
		return b.Undated
	}
	if !a.At.Equal(b.At) {
		return a.At.Before(b.At)
	}
	return a.Kind < b.Kind
}
