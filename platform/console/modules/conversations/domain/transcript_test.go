package domain

import (
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

// countUnread's derivation table: a message counts by KIND alone, never by
// re-deriving "is this mine" from the sender — transcriptKind already folded
// that into contract.MsgLocal before this function ever sees a message.
func TestCountUnreadByKind(t *testing.T) {
	const (
		before = "2026-08-13T10:00:00Z"
		after  = "2026-08-13T11:00:00Z"
	)
	cases := []struct {
		kind  string
		count bool
	}{
		{contract.MsgSignal, true},
		{contract.MsgAgent, true},
		{contract.MsgRelay, true},
		{contract.MsgAck, false},
		{contract.MsgLocal, false},
	}
	for _, tc := range cases {
		msgs := []contract.Message{{Kind: tc.kind, At: after}}
		got, _, _ := CountUnread(msgs, before)
		want := 0
		if tc.count {
			want = 1
		}
		if got != want {
			t.Fatalf("%s: count=%d, want %d", tc.kind, got, want)
		}
	}
}

// Two counted messages after the watermark count twice, and the newest
// counted message is reported however many uncounted messages sit above it.
func TestCountUnreadCountsEveryCountedMessageAndTracksTheNewest(t *testing.T) {
	msgs := []contract.Message{
		{Kind: contract.MsgSignal, At: "2026-08-13T10:00:00Z", Text: "an alert"},
		{Kind: contract.MsgAgent, At: "2026-08-13T10:05:00Z", Text: "the answer"},
		{Kind: contract.MsgAck, At: "2026-08-13T10:06:00Z", Text: "🔧 On it…"},
	}
	count, newest, ok := CountUnread(msgs, "")
	if count != 2 {
		t.Fatalf("count=%d, want 2", count)
	}
	if !ok || newest.Kind != contract.MsgAgent || newest.Text != "the answer" {
		t.Fatalf("newest counted message wrong: ok=%v newest=%+v", ok, newest)
	}
}

// An empty watermark counts from the beginning — a thread never read has
// nothing to be "after".
func TestCountUnreadWithNoWatermarkCountsEverything(t *testing.T) {
	msgs := []contract.Message{{Kind: contract.MsgAgent, At: "2026-08-13T10:00:00Z"}}
	count, _, ok := CountUnread(msgs, "")
	if count != 1 || !ok {
		t.Fatalf("count=%d ok=%v, want 1/true", count, ok)
	}
}

// A message already read (at or before the watermark) does not count, even
// though it is still the newest counted message on the thread.
func TestCountUnreadMessageAtTheWatermarkIsRead(t *testing.T) {
	msgs := []contract.Message{{Kind: contract.MsgAgent, At: "2026-08-13T10:00:00Z"}}
	count, newest, ok := CountUnread(msgs, "2026-08-13T10:00:00Z")
	if count != 0 {
		t.Fatalf("a message at the watermark must not count: %d", count)
	}
	if !ok || newest.Kind != contract.MsgAgent {
		t.Fatalf("the newest counted message is reported whether or not it counts: ok=%v newest=%+v", ok, newest)
	}
}

// A console user's own message never counts: transcriptKind already mapped
// it to contract.MsgLocal, regardless of whose words they were.
func TestCountUnreadExcludesLocalMessages(t *testing.T) {
	msgs := []contract.Message{{Kind: contract.MsgLocal, At: "2026-08-13T11:00:00Z", Sender: "kim"}}
	count, _, ok := CountUnread(msgs, "2026-08-13T10:00:00Z")
	if count != 0 || ok {
		t.Fatalf("a local message must never count or become the newest counted message: count=%d ok=%v", count, ok)
	}
}

// An internal round never counts, whatever KIND it carries — a coordinator's
// own reply to a causedBy member reaching back up is still contract.MsgAgent (it is a
// real answer, delivered to every other bound channel the same as any
// other), but countUnread must skip it the same way it skips contract.MsgAck, or a
// dozen internal round-trips read as a dozen unread messages.
func TestCountUnreadExcludesInternalMessages(t *testing.T) {
	msgs := []contract.Message{{Kind: contract.MsgAgent, At: "2026-08-13T11:00:00Z", InternalRound: true}}
	count, _, ok := CountUnread(msgs, "2026-08-13T10:00:00Z")
	if count != 0 || ok {
		t.Fatalf("an internal message must never count or become the newest counted message: count=%d ok=%v", count, ok)
	}
}

// inputIDOf must recover the WHOLE input id even when that id is itself
// colon-delimited — internal/chat/coordinate.go's member-result dedup ids
// ("member:<conversation>:<runId>", "escalate:<conversation>:<nanotime>") are
// exactly this shape. Splitting on every ':' and demanding 4 parts silently
// returned "" for these (item #15 QA, bug 2): the live buffer's copy of a
// member's result then carried recordID "", so mergeTranscript could never
// recognize it as the same message as the durable record's, and the result
// rendered twice.
func TestInputIDOfRecoversAColonDelimitedInputID(t *testing.T) {
	cases := []struct {
		name, opID, want string
	}{
		{"plain id", "input:coord-root:in-1a2b3c:console", "in-1a2b3c"},
		{"member dedup id", "input:coord-root:member:member-xw4h5:01998abc:console", "member:member-xw4h5:01998abc"},
		{"escalate dedup id", "input:coord-root:escalate:member-xw4h5:abc123:console", "escalate:member-xw4h5:abc123"},
		{"not an input op", "send:coord-root:console:r1", ""},
		{"malformed", "input:onlyoneconstituent", ""},
	}
	for _, tc := range cases {
		if got := InputIDOf(tc.opID); got != tc.want {
			t.Errorf("%s: InputIDOf(%q) = %q, want %q", tc.name, tc.opID, got, tc.want)
		}
	}
}

// runIDOf mirrors the manager's own ParseRunReplyOpID (internal/chat/ops.go):
// the run id is the REMAINDER after the third ':', never assumed colon-free,
// so the two sides of this op id cannot drift apart on what a run id may
// contain.
// B4: the published shape (docs/contracts/channel-adapter.md, "Delivery
// operation ids are published shapes") anchors `input:<conversation>:<input>:
// <channel>` BY POSITION — conversation and channel are Kubernetes names and
// cannot contain the separator, so whatever sits between the first and the
// last ':' is the free-form segment, however many separators IT contains.
// This is the same property TestInputIDOfRecoversAColonDelimitedInputID pins
// above; this case states it against the contract's own wording rather than
// a specific coordination dedup id shape.
func TestInputIDOfAnchorsOnThePublishedShapeByPosition(t *testing.T) {
	got := InputIDOf("input:conv-1:free:form:with:separators:console")
	if want := "free:form:with:separators"; got != want {
		t.Fatalf("got %q, want %q — conversation and channel must still be recovered by position", got, want)
	}
}

func TestRunIDOfRecoversAColonDelimitedRunID(t *testing.T) {
	cases := []struct {
		name, opID, want string
	}{
		{"plain id", "send:coord-root:console:r1", "r1"},
		{"colon-bearing run id", "send:coord-root:console:part1:part2", "part1:part2"},
		{"not a send op", "input:coord-root:in-1:console", ""},
	}
	for _, tc := range cases {
		if got := RunIDOf(tc.opID); got != tc.want {
			t.Errorf("%s: RunIDOf(%q) = %q, want %q", tc.name, tc.opID, got, tc.want)
		}
	}
}

// Severity is gated to the "signal" kind, mirroring SignalPayload: it must
// never leak onto an answer, relay or notice even if the field were set.
func TestOnlySignalsCarrySeverity(t *testing.T) {
	for _, kind := range []string{"answer", "relay", "notice"} {
		m := &contract.OpMessage{Kind: kind, Body: "some text", Severity: "critical"}
		if s := SignalSeverity(m); s != "" {
			t.Errorf("%s offered a severity to carry: %q", kind, s)
		}
	}
}
