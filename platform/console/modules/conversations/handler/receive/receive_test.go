package receive_test

import (
	"context"
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/handler/receive"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/source"
)

type revisions struct{ seen []string }

func (r *revisions) NoteRevision(rev string) { r.seen = append(r.seen, rev) }

func fixture() (*receive.Handler, *source.Transcripts, *revisions) {
	tr := source.NewTranscripts()
	rev := &revisions{}
	return receive.New(tr, rev), tr, rev
}

func apply(t *testing.T, h *receive.Handler, ops ...contract.Op) {
	t.Helper()
	for _, op := range ops {
		if err := h.ReceiveOp(context.Background(), op); err != nil {
			t.Fatalf("op %s (%s): %v", op.ID, op.Kind, err)
		}
	}
}

func send(id, thread string, m contract.OpMessage) contract.Op {
	op := contract.Op{ID: id, Channel: "console", Kind: contract.OpSend, Message: &m}
	if thread != "" {
		op.ThreadID = &thread
	}
	return op
}

func TestEnsureTopicClearsTheArchivedFlagOfTheThreadItIsGiven(t *testing.T) {
	h, tr, _ := fixture()
	tid := "console-7f3c-uid"
	tr.Archive(tid)
	apply(t, h, contract.Op{ID: "topic:task-abc:console", Channel: "console", Kind: contract.OpEnsureTopic, ThreadID: &tid})
	if tr.Archived(tid) {
		t.Fatal("a reopen arrives as an ensure-topic and must make the thread typeable again")
	}
}

func TestEnsureTopicWithoutAnAssignedThreadIDErrors(t *testing.T) {
	h, _, _ := fixture()
	empty := ""
	for _, tid := range []*string{nil, &empty} {
		err := h.ReceiveOp(context.Background(), contract.Op{ID: "topic:gone:console", Kind: contract.OpEnsureTopic, ThreadID: tid})
		if err == nil {
			t.Fatal("an ensure-topic with no thread id must error, not invent one")
		}
	}
}

func TestDeleteConversationAndCloseTopicWithoutAThreadIDError(t *testing.T) {
	h, tr, _ := fixture()
	msg := contract.OpMessage{Kind: "notice", Body: "This conversation has been deleted."}
	for _, op := range []contract.Op{
		{ID: "gone:conv-1:console", Kind: contract.OpDeleteConversation, Conversation: "conv-1", Message: &msg},
		{ID: "close:conv-2:console", Kind: contract.OpCloseTopic, Conversation: "conv-2"},
	} {
		if err := h.ReceiveOp(context.Background(), op); err == nil {
			t.Fatalf("%s with no threadId must error, never succeed silently", op.Kind)
		}
	}
	if len(tr.Thread("")) != 0 {
		t.Fatal("nothing must be appended without a thread to append to")
	}
}

func TestDeleteConversationLeavesAnArchivedReadableTranscriptWithATombstone(t *testing.T) {
	h, tr, _ := fixture()
	thread := "console-uid-1"
	apply(t, h, send("send:1", thread, contract.OpMessage{Kind: "answer", Body: "done"}))
	msg := contract.OpMessage{Kind: "notice", Body: "This conversation has been deleted."}
	apply(t, h, contract.Op{ID: "gone:c:console", Channel: "console", Kind: contract.OpDeleteConversation, ThreadID: &thread, Message: &msg})
	if !tr.Archived(thread) {
		t.Fatal("a deleted conversation's thread must be archived: nothing is left to reply to")
	}
	got := tr.Thread(thread)
	if len(got) < 3 || !strings.Contains(got[1].Text, "deleted") {
		t.Fatalf("the history and the tombstone must stay readable: %+v", got)
	}
}

func TestCloseTopicArchivesTheThread(t *testing.T) {
	h, tr, _ := fixture()
	thread := "console-uid-1"
	apply(t, h, contract.Op{ID: "close:c:console", Kind: contract.OpCloseTopic, ThreadID: &thread})
	if !tr.Archived(thread) {
		t.Fatal("close-topic must archive the thread")
	}
}

func TestAnUnknownOpKindAndASendWithoutAMessageError(t *testing.T) {
	h, _, _ := fixture()
	if err := h.ReceiveOp(context.Background(), contract.Op{ID: "x", Kind: "teleport"}); err == nil {
		t.Fatal("an unknown kind must be an error the adapter logs")
	}
	if err := h.ReceiveOp(context.Background(), contract.Op{ID: "y", Kind: contract.OpSend}); err == nil {
		t.Fatal("a send without a message must be an error")
	}
}

func TestRedeliveredSendRendersOnce(t *testing.T) {
	h, tr, _ := fixture()
	op := send("send:42", "console-uid-1", contract.OpMessage{Kind: "answer", Body: "done"})
	apply(t, h, op, op) // at-least-once: the manager may redeliver
	if msgs := tr.Thread("console-uid-1"); len(msgs) != 1 {
		t.Fatalf("redelivered op must render once, got %d: %+v", len(msgs), msgs)
	}
}

func TestRelayIsAttributedAndAcksAreDistinct(t *testing.T) {
	h, tr, _ := fixture()
	thread := "console-uid-1"
	apply(t, h,
		send("s1", thread, contract.OpMessage{Kind: "relay", Origin: "telegram", Sender: "kim", Body: "look at this"}),
		send("s2", thread, contract.OpMessage{Kind: "notice", Body: "🔧 On it…"}),
		send("s3", thread, contract.OpMessage{Kind: "answer", Body: "restarted the deployment"}),
	)
	msgs := tr.Thread(thread)
	if len(msgs) != 3 {
		t.Fatalf("got %d messages", len(msgs))
	}
	if msgs[0].Kind != contract.MsgRelay || msgs[0].Sender != "telegram/kim" || !strings.Contains(msgs[0].Text, "look at this") {
		t.Fatalf("relay not attributed: %+v", msgs[0])
	}
	if msgs[1].Kind != contract.MsgAck {
		t.Fatalf("ack not classified: %+v", msgs[1])
	}
	if msgs[2].Kind != contract.MsgAgent {
		t.Fatalf("agent output should not be an ack: %+v", msgs[2])
	}
}

func TestChannelNoticeWithoutAThreadIsStillVisible(t *testing.T) {
	h, tr, _ := fixture()
	apply(t, h, send("n1", "", contract.OpMessage{Kind: "notice", Body: "🤖 **Agents**: /ops"}))
	if msg := tr.Thread("channel:console"); len(msg) != 1 || !strings.Contains(msg[0].Text, "Agents") {
		t.Fatalf("channel-level notice lost: %+v", msg)
	}
}

// An ack coming back means the manager took what the reader typed.
func TestAnAckConfirmsThePendingLocalMessage(t *testing.T) {
	h, tr, _ := fixture()
	thread := "console-uid-1"
	tr.AppendLocal("local:1", thread, "kim", "restart it")
	apply(t, h, send("ack1", thread, contract.OpMessage{Kind: "notice", Body: "🔧 On it…"}))
	msgs := tr.Thread(thread)
	if len(msgs) != 2 || msgs[0].Pending {
		t.Fatalf("ack must confirm the pending message: %+v", msgs)
	}
}

// A message typed HERE and the copy the manager delivers back are ONE message:
// the delivered copy CONFIRMS the bubble already on screen, without comparing
// text to anything.
func TestOwnMessageDeliveredBackConfirmsInsteadOfDuplicating(t *testing.T) {
	h, tr, _ := fixture()
	thread := "console-uid-1"
	tr.AppendLocal("local:1", thread, "kim", "restart it")
	apply(t, h, send("input:conv:in-9:console", thread, contract.OpMessage{Kind: "relay", Origin: "console", Sender: "kim", Body: "restart it"}))
	msgs := tr.Thread(thread)
	if len(msgs) != 1 {
		t.Fatalf("one message typed, one message shown: %+v", msgs)
	}
	if msgs[0].Kind != contract.MsgLocal || msgs[0].Sender != "kim" || msgs[0].Text != "restart it" || msgs[0].Pending {
		t.Fatalf("the reader's own words, attributed to them: %+v", msgs[0])
	}
	if msgs[0].RecordID != "in-9" {
		t.Fatalf("the bubble must stand for the input it is, so a merge cannot double it: %+v", msgs[0])
	}
}

// A message from ANOTHER surface is somebody else's words, however it arrives.
func TestDeliveredMessageFromAnotherSurfaceStaysARelay(t *testing.T) {
	h, tr, _ := fixture()
	thread := "console-uid-1"
	apply(t, h, send("input:conv:in-3:console", thread, contract.OpMessage{Kind: "relay", Origin: "telegram", Sender: "kim", Body: "have a look"}))
	msg := tr.Thread(thread)[0]
	if msg.Kind != contract.MsgRelay || msg.Sender != "telegram/kim" || msg.RecordID != "in-3" {
		t.Fatalf("a remote sender keeps their attribution and names its input: %+v", msg)
	}
}

// A member-result delivery op embeds the coordination dedup id, which is itself
// colon-delimited; it must still correlate with the durable record.
func TestRecordIDIsTheFullColonBearingInputID(t *testing.T) {
	h, tr, _ := fixture()
	apply(t, h, send("input:coord-root:member:member-xw4h5:01998abc:console", "coord-root",
		contract.OpMessage{Kind: "signal", Source: "alerts", Body: "the ha report"}))
	got := tr.Thread("coord-root")
	if len(got) != 1 || got[0].RecordID != "member:member-xw4h5:01998abc" {
		t.Fatalf("want the full dedup id preserved, got %+v", got)
	}
}

// A member's result (or the task invoke handed down) must never render as a
// bubble: the invoke card built from the member's own conversation already shows
// the exchange in full.
func TestAMemberOriginSignalRendersNowhere(t *testing.T) {
	h, tr, _ := fixture()
	apply(t, h, send("input:coord-root:member:member-xw4h5:01998abc:console", "coord-root",
		contract.OpMessage{Kind: "signal", Source: "member-xw4h5", OriginKind: "member", Body: "the ha report"}))
	if got := tr.Thread("coord-root"); len(got) != 0 {
		t.Fatalf("a member-origin signal must render nowhere on the console: %+v", got)
	}
}

// The manager's own corrective input is NOT plumbing: shown like a signal but
// attributed to the manager, not to the SignalSource its Source field would name.
func TestAManagerOriginSignalIsAttributedToTheManager(t *testing.T) {
	h, tr, _ := fixture()
	apply(t, h, send("input:coord-root:in-9:console", "coord-root",
		contract.OpMessage{Kind: "signal", Source: "move-per-turn", OriginKind: "manager", Body: "You ended a turn without a move."}))
	got := tr.Thread("coord-root")
	if len(got) != 1 || got[0].Kind != contract.MsgSignal || got[0].Sender != "manager" {
		t.Fatalf("a manager-origin signal must render as one signal card from the manager: %+v", got)
	}
	if !strings.Contains(got[0].Text, "You ended a turn without a move.") || got[0].Payload != "" || got[0].RecordID != "in-9" {
		t.Fatalf("text inline, no payload, the input id kept: %+v", got[0])
	}
}

func TestAnOrdinarySignalRendersWithAnyOriginKindAndCarriesItsSeverity(t *testing.T) {
	h, tr, _ := fixture()
	apply(t, h,
		send("input:c1:in-1:console", "c1", contract.OpMessage{Kind: "signal", Source: "cluster-events", OriginKind: "signal", Body: "disk at 99%", Severity: "critical"}),
		send("input:c1:in-2:console", "c1", contract.OpMessage{Kind: "signal", Source: "cluster-events", Body: "disk at 98%"}))
	got := tr.Thread("c1")
	if len(got) != 2 || got[0].Kind != contract.MsgSignal || got[1].Kind != contract.MsgSignal {
		t.Fatalf("an ordinary signal origin must render as always: %+v", got)
	}
	if got[0].Severity != "critical" || got[1].Severity != "" {
		t.Fatalf("severity is carried structured when present and empty when not: %q %q", got[0].Severity, got[1].Severity)
	}
	if got[0].Payload != "disk at 99%" {
		t.Fatalf("the event document travels apart from the card: %q", got[0].Payload)
	}
}

func TestTheVocabularyRevisionIsForwarded(t *testing.T) {
	h, _, rev := fixture()
	h.NoteVocabularyRevision("r7")
	if len(rev.seen) != 1 || rev.seen[0] != "r7" {
		t.Fatalf("seen = %v", rev.seen)
	}
}
