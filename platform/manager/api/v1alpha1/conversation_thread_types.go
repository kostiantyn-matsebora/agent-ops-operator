package v1alpha1

import (
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// OriginReader names the reader who started a conversation, in the key space of
// the channel they started it from. Keys are per-channel by construction — each
// surface salts its own — so the channel is not decoration: stamping this key
// on another channel's binding would record a reader nothing can match.
type OriginReader struct {
	// Channel names the bound channel whose key space Key belongs to.
	Channel string `json:"channel"`
	// Key is the reporting adapter's opaque reader key, matched only within
	// Channel's own key space.
	Key string `json:"key"`
}

// ThreadBinding pins one bound channel to its conversation thread.
type ThreadBinding struct {
	// Channel name (same namespace).
	Channel string `json:"channel"`
	// ThreadID — an opaque string in the channel type's own id space (e.g. a
	// Telegram forum topic id in decimal, a Slack ts).
	ThreadID string `json:"threadId"`
	// ReadAt is how far this thread has been SEEN — reported by the adapter that
	// serves the channel, never inferred. MONOTONIC: it only moves forward, and
	// the manager clamps it to its own clock, so neither a stale client nor a
	// skewed one can un-read a thread or mark future activity read.
	//
	// Per THREAD, therefore per CHANNEL: a conversation bound to Telegram and the
	// console has two audiences reading it in two places, and one shared mark
	// would let a Telegram reader clear the console's.
	//
	// AN OPAQUE RFC3339(-NANO) STRING, NEVER metav1.Time. metav1.Time's
	// MarshalJSON truncates to WHOLE-SECOND precision on the round trip through
	// the API server — UnmarshalJSON on the way IN preserves sub-second digits,
	// the loss is in STORAGE — so a watermark stamped from a message's own
	// full-precision timestamp could round-trip to a value that same message's
	// timestamp still reads as strictly after, leaving the thread it was meant
	// to clear unread forever. A plain string stores exactly the bytes it was
	// given. Parse with ParseWatermark; never compare it as a time.Time
	// directly.
	// +optional
	ReadAt *string `json:"readAt,omitempty"`
	// ReadTracked marks a binding created by a manager that tracks reads. It is
	// what tells a NEVER-READ binding from a PRE-UPGRADE one — both look like "a
	// binding with no readAt", and no timestamp can separate them, exactly as
	// with status.runs[].deliveryTracked.
	//
	// Absent (an older manager bound the thread): treated as READ, so upgrading
	// never presents the whole namespace as new.
	// Set with no ReadAt: genuinely unseen, and unread.
	// +optional
	ReadTracked bool `json:"readTracked,omitempty"`
	// Readers is the PER-IDENTITY watermark, for transports that can tell one
	// reader from another. ReadAt above stays the CHANNEL-WIDE mark and is not
	// replaced by this: a Telegram topic is read or it is not, and there is
	// nobody to attribute that to — so an adapter reporting no reader keeps
	// reporting only the channel-wide mark and stays fully conformant.
	//
	// BOUNDED at MaxReadersPerThread, oldest watermark evicted first, because
	// this list grows with readers × conversations. Eviction is not a loss: an
	// evicted reader falls back to the channel-wide mark, exactly as a reader
	// who has never reported does.
	// +optional
	Readers []ReaderMark `json:"readers,omitempty"`
	// UndeliveredReply names the run whose reply failed delivery to this
	// thread and has not yet succeeded — the run id, not the text, exactly
	// as this project never stores rendered text on the CR. Cleared the
	// moment delivery to this thread succeeds.
	//
	// Durable state, not telemetry: it is what lets an operator diagnose an
	// empty-looking chat thread from the object alone, without reading
	// manager logs, and it is what reconciliation re-derives the "send" op
	// from after a restart or a transient transport failure.
	// +optional
	UndeliveredReply string `json:"undeliveredReply,omitempty"`
	// Claim records which manager replica currently owns dispatching this
	// thread's outstanding ensure-topic op to a polling adapter, and when.
	// Written and cleared ONLY by the current leader-election Lease holder
	// (durable-chat-ops-broker) — never by a non-leader, however current its
	// own cached view of this object looks.
	//
	// Absent: no claim outstanding and no replica currently owns dispatching
	// it.
	// +optional
	Claim *OpClaim `json:"claim,omitempty"`
}

// MaxReadersPerThread bounds the per-identity overlay on one binding.
const MaxReadersPerThread = 50

// OpClaim records which replica is dispatching a thread's pending
// ensure-topic op, and since when. The durable, restart-surviving substitute
// for what used to live only in a dead process's in-memory OpQueue.
type OpClaim struct {
	// Holder identifies the replica that wrote this claim — the same identity
	// the leader-election Lease records. Compared against the CURRENT Lease
	// holder on every reconcile: a mismatch means the writing replica is no
	// longer leader, and the claim is cleared at once rather than waited out.
	Holder string `json:"holder"`
	// ClaimedAt is when the claim was written. A claim older than the
	// configured staleness bound, on a thread still carrying no threadId, is
	// treated as abandoned and cleared by the current leader.
	ClaimedAt metav1.Time `json:"claimedAt"`
}

// ReaderMark is one identity's watermark on a thread.
type ReaderMark struct {
	// Key identifies the reader and is OPAQUE to the manager — a salted hash
	// the reporting adapter computed. The manager never derives it, never
	// interprets it, and stores no identity it was derived from, so a
	// conversation records THAT someone read it without recording WHO. Same
	// contract as ThreadID and RuntimeContextID.
	Key string `json:"key"`
	// ReadAt carries the same opaque RFC3339(-Nano) string as
	// ThreadBinding.ReadAt, for the same reason — see that field's comment.
	// +optional
	ReadAt *string `json:"readAt,omitempty"`
}

// Watermark returns how far a reader has seen this thread: their own mark when
// they have one, and the CHANNEL-WIDE mark otherwise.
//
// The fallback is the whole reason eviction is safe. A reader who has never
// reported and one whose entry was evicted are indistinguishable here, and both
// inherit where the channel as a whole got to — so a teammate joining today is
// not handed a namespace-sized backlog they can act on none of, which is the
// ReadTracked backfill argument one level down.
func (t *ThreadBinding) Watermark(reader string) *string {
	if reader != "" {
		for i := range t.Readers {
			if t.Readers[i].Key == reader {
				return t.Readers[i].ReadAt
			}
		}
	}
	return t.ReadAt
}

// ParseWatermark parses a ReadAt string into a comparable time.Time. It is the
// ONE place a stored or reported watermark is interpreted — Unread uses it
// below, and the HTTP read-report handler uses it too, so a malformed
// watermark reads the same way on both sides of the write.
//
// An empty or unparsable string reports !ok. Nothing today writes such a
// value, but a reader must not panic on one it did not itself produce — it is
// treated the same as "no watermark at all", conservatively.
func ParseWatermark(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	return t, err == nil
}

// Unread reports whether this thread has activity newer than its watermark,
// given the conversation's last activity. It is the one implementation of the
// rule — the manager, the console and the tests all read it from here.
//
// A binding without ReadTracked predates the mechanism and is READ. A tracked
// binding with no watermark is bound and never seen, so it is UNREAD. Otherwise
// activity strictly after the watermark is unread.
//
// reader is the OPAQUE key of the identity asking; empty asks the channel-wide
// question ("has this thread been seen at all"), which is the only question a
// transport with no reader identity can answer.
func (t *ThreadBinding) Unread(lastActivity *metav1.Time, reader string) bool {
	if !t.ReadTracked {
		return false
	}
	at := t.Watermark(reader)
	if at == nil {
		return true
	}
	parsed, ok := ParseWatermark(*at)
	if !ok {
		// Carries no usable information — the same as no watermark at all.
		return true
	}
	if lastActivity == nil {
		return false
	}
	return lastActivity.After(parsed)
}

// ConversationBudget is a Coordinator-rooted conversation's own resource
// ceiling, snapshotted at creation from its originating Coordinator's
// `limits` — and the running counts against it.
//
// PER-LEVEL, ON PURPOSE: nesting never pools a budget across levels. A
// conversation that is itself a Coordinator's root enforces only its OWN
// budget, independent of any ancestor's — a nested Coordinator's parent
// increments its own turns separately, on its own run.
type ConversationBudget struct {
	// MaxAgents ceilings AgentsInvoked over this conversation's lifetime.
	// Zero means unset, not zero — enforcement supplies its own default.
	// +optional
	MaxAgents int32 `json:"maxAgents,omitempty"`
	// MaxTurns ceilings Turns.
	// +optional
	MaxTurns int32 `json:"maxTurns,omitempty"`
	// MaxMemberTurns is the per-task turn ceiling every member this
	// conversation invokes carries as its own `turnLimit`. Zero means unset.
	// +optional
	MaxMemberTurns int32 `json:"maxMemberTurns,omitempty"`
	// MaxParallelMembers ceilings how many members may be working at once.
	// Zero means unset.
	// +optional
	MaxParallelMembers int32 `json:"maxParallelMembers,omitempty"`
	// Deadline is the ABSOLUTE instant after which this conversation
	// escalates `budget-exceeded`, unless it already has this window — the
	// Coordinator's relative `limits.deadline` resolved against the start of
	// the current budget window (creation, then each root input), never
	// against a later clock.
	// +optional
	Deadline *metav1.Time `json:"deadline,omitempty"`
	// AgentsInvoked counts agents invoked over this conversation's lifetime,
	// incremented by the manager under optimistic concurrency as each
	// `invoke` succeeds.
	// +optional
	AgentsInvoked int32 `json:"agentsInvoked,omitempty"`
	// Turns counts completed runs on THIS conversation's own status,
	// incremented when its OWN run is recorded — not when a member's result
	// arrives as an input — so several members finishing at once is one
	// turn.
	// +optional
	Turns int32 `json:"turns,omitempty"`
	// DeadlineWindowSeconds is the length of `limits.deadline`, kept so each
	// root input can move Deadline to its own receipt plus this window.
	// +optional
	DeadlineWindowSeconds int64 `json:"deadlineWindowSeconds,omitempty"`
	// WindowStart is when the current budget window opened: the creation, or
	// the latest root input (a person's message, the initial or a recurrence
	// signal). Turns and Deadline count from here, and an escalation older
	// than it no longer holds the budget.
	// +optional
	WindowStart *metav1.Time `json:"windowStart,omitempty"`
}

// MaxCloseReason bounds ConversationStatus.CloseReason.
const MaxCloseReason = 256

// MaxBrief bounds ConversationStatus.Brief.
const MaxBrief = 512

// MaxConversationTitle bounds ConversationSpec.Title.
//
// This is NOT the transport-shaped-limit mistake the "no manager-side cut"
// rule (gotchas.md, invariants.md) warns against. That rule is about a
// MESSAGE BODY an adapter renders and a transport bounds in its own way
// (Telegram's own 128-rune topic-name cap, enforced only at
// channels/telegram/telegram.go's CreateTopic). Title is a different thing:
// a ConversationSpec field, stored permanently in the API server and
// returned on every list/watch of this object, set directly from
// attacker-or-adopter-controlled text (an alert or chat payload, an
// addressed command's task, an invoked member's entry) with no per-transport
// cap standing between the input and etcd. Every other free-text field on
// this type IS bounded here (CloseReason, EscalationMessage,
// RecordedInput.Text) — Title was the one exception, able to grow to
// whatever the inbound request body's own limit allowed.
const MaxConversationTitle = 500

// BoundConversationTitle truncates s to MaxConversationTitle runes, applied
// at every site that sets ConversationSpec.Title from request-shaped text
// (internal/httpapi/signals.go's title construction, internal/chat's
// CreateTaskConversation and memberTitle). Rune-safe — a Title carries an
// emoji prefix (🛠, 🤖, 🤝, 🔍) ahead of the caller's own words, and a byte
// slice would cut a multi-byte character in half.
func BoundConversationTitle(s string) string {
	runes := []rune(s)
	if len(runes) <= MaxConversationTitle {
		return s
	}
	return string(runes[:MaxConversationTitle])
}
