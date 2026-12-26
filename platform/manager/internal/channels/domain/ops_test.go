package domain

import (
	"testing"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

func TestOpIDsRoundTripTheirParts(t *testing.T) {
	id := RunReplyOpID("c1", "tg", "run:1")
	got, ok := ParseRunReplyOpID(id)
	if !ok || got != (RunReply{Conversation: "c1", Channel: "tg", RunID: "run:1"}) {
		t.Fatalf("run reply id %q parsed as %+v %v (a run id may hold the separator)", id, got, ok)
	}
	if !IsRunReply(RunReplyOpID("c1", "tg", "r")) || IsRunReply(InputOpID("c1", "in", "tg")) {
		t.Fatal("only a send-shaped id is a run reply")
	}
	if c, channel, ok := ParseCloseTopicOpID(CloseTopicOpID("c1", "uid", "tg")); !ok || c != "c1" || channel != "tg" {
		t.Fatalf("close-topic id did not round trip: %q %q %v", c, channel, ok)
	}
	if _, _, ok := ParseCloseTopicOpID(DeleteConversationOpID("c1", "uid", "tg")); ok {
		t.Fatal("a delete-conversation id is not a close-topic id")
	}
}

func TestEnsureTopicOpIDIsDistinctPerReopenAndPerLife(t *testing.T) {
	first := EnsureTopicOpID("c1", "uid-a", "tg", 0)
	if first != "topic:c1:uid-a:tg" {
		t.Fatalf("a never-reopened conversation keeps the base shape, got %q", first)
	}
	if EnsureTopicOpID("c1", "uid-a", "tg", 1) == first {
		t.Fatal("a reopen must derive a distinct id, or it dedups against the original topic")
	}
	if EnsureTopicOpID("c1", "uid-b", "tg", 0) == first {
		t.Fatal("a recreated conversation under a reused name must derive a distinct id")
	}
}

func TestOutKindFollowsTheOpsShape(t *testing.T) {
	for _, tc := range []struct {
		kind   OpKind
		stable bool
		want   command.Kind
	}{
		{OpDeleteConversation, false, command.KindOutDeleteConversation},
		{OpEnsureTopic, true, command.KindOutTopic},
		{OpCloseTopic, true, command.KindOutTopic},
		{OpSend, true, command.KindOutStable},
		{OpSend, false, command.KindOutEphemeral},
	} {
		if got := OutKind(tc.kind, tc.stable); got != tc.want {
			t.Errorf("OutKind(%s, stable=%v) = %s, want %s", tc.kind, tc.stable, got, tc.want)
		}
	}
}

func TestOutKeyIsTheConversationAndGeneralWhenThereIsNone(t *testing.T) {
	if OutKey("") != GeneralKey || ConversationFromKey(OutKey("")) != "" {
		t.Fatal("an op bound to no conversation orders under the general key")
	}
	if ConversationFromKey(OutKey("c1")) != "c1" {
		t.Fatal("a conversation's key must read back as the conversation")
	}
}

func TestStateAfterFailIsRetryingUntilTheAttemptsRunOut(t *testing.T) {
	if got := StateAfterFail(command.CodeUnavailable, 1, 3); got != command.StateRetrying {
		t.Fatalf("a retryable failure with attempts left retries, got %s", got)
	}
	if got := StateAfterFail(command.CodeUnavailable, 3, 3); got != command.StateDead {
		t.Fatalf("a failure on the last attempt is dead, got %s", got)
	}
}

func TestSlotsOrderDatedBeforeUndatedThenTimeThenKind(t *testing.T) {
	at := time.Unix(100, 0)
	reply := Slot{Kind: SlotRunReply, At: at}
	input := Slot{Kind: SlotInput, At: at}
	if !reply.Before(input) || input.Before(reply) {
		t.Fatal("a run reply precedes an input stamped the same instant")
	}
	if !input.Before(Slot{Kind: SlotReopenNotice, Undated: true}) {
		t.Fatal("anything dated precedes an undated entry")
	}
	if !(Slot{Kind: SlotInput, At: at}).Before(Slot{Kind: SlotReopenNotice, At: at.Add(time.Second)}) {
		t.Fatal("time orders before kind")
	}
}
