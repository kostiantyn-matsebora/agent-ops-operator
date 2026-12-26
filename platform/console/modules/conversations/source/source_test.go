package source

import (
	"strings"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

func TestReaderKeyIsSaltedStableAndDegradesToChannelWide(t *testing.T) {
	a, b := readerKey("pepper", "alice@example.com"), readerKey("pepper", "alice@example.com")
	if a == "" || a != b || !strings.HasPrefix(a, "sha256:") {
		t.Fatalf("a salted key is stable: %q %q", a, b)
	}
	if a == readerKey("other", "alice@example.com") || a == readerKey("pepper", "bob@example.com") {
		t.Fatal("the key depends on both the salt and the identity")
	}
	// an unsalted digest of a known address is confirmable, so with no salt there is no key at all
	if readerKey("", "alice@example.com") != "" || readerKey("pepper", "") != "" {
		t.Fatal("no salt, or no identity, means the channel-wide mark")
	}
}

func TestTheVocabularyWakesSubscribersOnlyOnAChange(t *testing.T) {
	v := NewVocabulary(nil)
	wake, cancel := v.Subscribe()
	defer cancel()
	woken := func() bool {
		select {
		case <-wake:
			return true
		default:
			return false
		}
	}
	v.NoteRevision("")
	v.NoteRevision("r1") // the first observation is covered by a snapshot fetch
	if woken() {
		t.Fatal("the first revision must not wake anybody")
	}
	v.NoteRevision("r1")
	if woken() {
		t.Fatal("the same revision is not a change")
	}
	v.NoteRevision("r2")
	if !woken() {
		t.Fatal("a changed revision must wake the subscriber")
	}
	cancel()
	if _, open := <-wake; open {
		t.Fatal("cancelling closes the subscription")
	}
	v.NoteRevision("r3") // must not panic on a cancelled subscriber
}

func TestFirstSightIsOncePerOpAndBounded(t *testing.T) {
	tr := NewTranscripts()
	if !tr.FirstSight("op-1") || tr.FirstSight("op-1") {
		t.Fatal("an op renders once however often it arrives")
	}
	for i := range maxSeenOps + 5 {
		tr.FirstSight("filler-" + string(rune('a'+i%26)) + time.Duration(i).String())
	}
	if !tr.FirstSight("op-1") {
		t.Fatal("the oldest op ids are forgotten past the bound, so the memory stays bounded")
	}
}

func TestAThreadKeepsItsNewestMessagesAndTheNewestThreads(t *testing.T) {
	tr := NewTranscripts()
	for i := range maxThreadMessages + 10 {
		tr.Append(contract.Message{ID: time.Duration(i).String(), Thread: "t", Kind: contract.MsgAgent, Text: "x"}, false)
	}
	if got := tr.Thread("t"); len(got) != maxThreadMessages || got[len(got)-1].ID != time.Duration(maxThreadMessages+9).String() {
		t.Fatalf("a thread is bounded to its newest messages: %d", len(got))
	}
	for i := range maxThreads + 5 {
		tr.Append(contract.Message{ID: "m", Thread: "thread-" + time.Duration(i).String(), Kind: contract.MsgAgent}, false)
	}
	if tr.Thread("t") != nil {
		t.Fatal("the oldest touched thread is evicted past the bound")
	}
}

func TestAConfirmationMatchesOnOrderAndSenderNeverOnText(t *testing.T) {
	tr := NewTranscripts()
	tr.AppendLocal("l1", "t", "kim", "one")
	tr.AppendLocal("l2", "t", "sam", "two")
	if !tr.ConfirmLocal("t", "sam", "in-2") {
		t.Fatal("sam's own bubble is confirmed")
	}
	got := tr.Thread("t")
	if !got[0].Pending || got[1].Pending || got[1].RecordID != "in-2" || got[0].RecordID != "" {
		t.Fatalf("somebody else's bubble on a shared surface is left alone: %+v", got)
	}
	if tr.ConfirmLocal("t", "sam", "in-3") || tr.ConfirmLocal("nowhere", "kim", "in-4") {
		t.Fatal("a bubble that already stands for a message, or a thread with none, confirms nothing")
	}
}

func TestALongUnconfirmedLocalMessageStopsSpinning(t *testing.T) {
	tr := NewTranscripts()
	tr.Append(contract.Message{
		ID: "l", Thread: "t", Kind: contract.MsgLocal, Pending: true,
		At: time.Now().Add(-2 * pendingTTL).UTC().Format(time.RFC3339Nano),
	}, false)
	tr.AppendLocal("fresh", "t", "kim", "x")
	got := tr.Thread("t")
	if got[0].Pending || !got[1].Pending {
		t.Fatalf("only the stale bubble is released: %+v", got)
	}
}

func TestArchivingIsIdempotentAndAReopenClearsIt(t *testing.T) {
	tr := NewTranscripts()
	tr.Archive("t")
	tr.Archive("t")
	if got := tr.Thread("t"); len(got) != 1 || got[0].ID != "archived:t" || !tr.Archived("t") {
		t.Fatalf("close-topic is at-least-once, so one tombstone: %+v", got)
	}
	tr.Reopen("t")
	tr.Reopen("never-archived")
	if tr.Archived("t") {
		t.Fatal("a reopened thread is typeable again")
	}
}

func TestASlowSubscriberDropsInsteadOfBlockingTheWriter(t *testing.T) {
	tr := NewTranscripts()
	ch, cancel := tr.Subscribe()
	defer cancel()
	for range subscriberBuffer + 20 {
		tr.Append(contract.Message{ID: "m", Thread: "t", Kind: contract.MsgAgent}, false)
	}
	if len(ch) != subscriberBuffer {
		t.Fatalf("the buffer fills and the rest is dropped: %d", len(ch))
	}
}
