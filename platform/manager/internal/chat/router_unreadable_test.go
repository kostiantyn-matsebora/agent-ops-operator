package chat

import (
	"context"
	"errors"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// unreadableConversations is a Conversations store that cannot be listed, as a
// replica's is for the moments after it restarts and before its view is ready.
type unreadableConversations struct {
	state.Collection[state.ConversationRecord]
}

var errNotReady = errors.New("state store not ready")

func (unreadableConversations) List(context.Context, state.Index[state.ConversationRecord], string) ([]state.ConversationRecord, error) {
	return nil, errNotReady
}

// A reply that cannot be matched to a conversation because the store could
// not be read is a FAILURE, not "no conversation in this thread" — answering
// it as a no-op made a channel-carried reply look accepted when it was
// dropped, and the console reported an action that never happened.
// HandleMessage used to be the one caller proving this; ConversationByThread
// (its public wrapper over convByThread) is what every live caller —
// resolveReply (httpapi), GET /signal/threads — now depends on instead, so
// this tests it directly.
func TestConversationByThreadIsRefusedWhenTheStoreCannotBeRead(t *testing.T) {
	conv := boundConv("conv-1", "c1")
	r, _, _ := closeFixture(t, nsChannel("c1", "slack"), conv)
	r.Conversations = unreadableConversations{r.Conversations}

	_, err := r.ConversationByThread(context.Background(), nsChannel("c1", "slack"), "thread-c1")
	if !errors.Is(err, errNotReady) {
		t.Fatalf("ConversationByThread with an unreadable store = %v, want the read failure so the caller retries", err)
	}
}

// And the ordinary case stays what it was: a thread no conversation owns
// resolves to no match, not an error.
func TestConversationByThreadInAThreadNoConversationOwnsIsNoMatch(t *testing.T) {
	r, _, _ := closeFixture(t, nsChannel("c1", "slack"))
	conv, err := r.ConversationByThread(context.Background(), nsChannel("c1", "slack"), "nobody-has-this")
	if err != nil {
		t.Fatalf("an unowned thread must stay a no-op, got %v", err)
	}
	if conv != nil {
		t.Fatalf("an unowned thread must resolve to no conversation, got %+v", conv)
	}
}
