package source

import (
	"sync"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/domain"
)

// The live wire: what the manager posts to the console's threads, kept in memory
// and streamed to browsers. Deliberately ephemeral and bounded: the durable
// record of a conversation is status.runs[], and every read merges the two
// (domain.MergeTranscript), so a thread shows its full history whether or not
// the buffer still holds it. What a restart genuinely loses is what was never
// CR state at all: acks and other manager notices.

const (
	// maxThreadMessages bounds one thread's live buffer.
	maxThreadMessages = 200
	// maxThreads bounds how many threads are retained (oldest touched first).
	maxThreads = 200
	// maxSeenOps bounds the op ids remembered for dedup.
	maxSeenOps = 4096
	// subscriberBuffer is how many messages a slow browser may lag by.
	subscriberBuffer = 128
	// pendingTTL gives a locally-sent message this long to be confirmed by an
	// incoming op before it is shown as unconfirmed.
	pendingTTL = 2 * time.Minute
)

// Transcripts holds every live thread buffer.
type Transcripts struct {
	mu       sync.Mutex
	threads  map[string]*threadLog
	order    []string // touch order for eviction
	seen     map[string]bool
	seenRing []string

	subMu  sync.Mutex
	subs   map[int]chan contract.Message
	nextID int
}

type threadLog struct {
	messages []contract.Message
	// archived: the conversation was closed and its thread ended. The buffer is
	// kept, since a closed conversation's last exchange is exactly what someone
	// wants to read, but the UI stops offering a reply box for it.
	archived bool
}

// NewTranscripts builds an empty store.
func NewTranscripts() *Transcripts {
	return &Transcripts{
		threads: map[string]*threadLog{},
		seen:    map[string]bool{},
		subs:    map[int]chan contract.Message{},
	}
}

// FirstSight records an op id and reports whether it is new. Channel ops are
// at-least-once, so a redelivered op must render exactly once.
func (t *Transcripts) FirstSight(opID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.seen[opID] {
		return false
	}
	t.seen[opID] = true
	t.seenRing = append(t.seenRing, opID)
	if len(t.seenRing) > maxSeenOps {
		delete(t.seen, t.seenRing[0])
		t.seenRing = t.seenRing[1:]
	}
	return true
}

// ConfirmLocal marks the bubble a delivered copy stands for as durable and
// republishes it, so the UI drops its "sending…" label.
//
// Matched on ORDER and, when both are known, on the SENDER, never on the text.
// FIFO is sound because the manager delivers a thread's messages in the order it
// took them.
func (t *Transcripts) ConfirmLocal(thread, sender, record string) bool {
	t.mu.Lock()
	log := t.threads[thread]
	if log == nil {
		t.mu.Unlock()
		return false
	}
	for i := range log.messages {
		m := &log.messages[i]
		if m.Kind != contract.MsgLocal || m.RecordID != "" {
			continue // not a local bubble, or already standing for a message
		}
		if sender != "" && m.Sender != "" && m.Sender != sender {
			continue // somebody else's message on a shared surface
		}
		m.Pending = false
		m.RecordID = record
		confirmed := *m
		t.mu.Unlock()
		t.publish(confirmed)
		return true
	}
	t.mu.Unlock()
	return false
}

// AppendLocal records a message typed in this console as pending. Nothing
// reading this buffer ever posts it back inbound.
func (t *Transcripts) AppendLocal(id, thread, sender, text string) contract.Message {
	msg := contract.Message{ID: id, Thread: thread, Kind: contract.MsgLocal, Sender: sender, Text: text, At: domain.NowRFC3339(), Pending: true}
	t.Append(msg, false)
	return msg
}

// Append stores and publishes a message; confirmPending clears the thread's
// outstanding local messages (an ack or a relay coming back means the manager
// took them).
func (t *Transcripts) Append(msg contract.Message, confirmPending bool) { //nolint:revive // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	t.mu.Lock()
	log := t.threadLocked(msg.Thread)
	var confirmed []contract.Message
	if confirmPending {
		for i := range log.messages {
			if log.messages[i].Pending {
				log.messages[i].Pending = false
				confirmed = append(confirmed, log.messages[i])
			}
		}
	}
	log.messages = append(log.messages, msg)
	if len(log.messages) > maxThreadMessages {
		log.messages = log.messages[len(log.messages)-maxThreadMessages:]
	}
	t.mu.Unlock()

	for _, c := range confirmed { //nolint:gocritic // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
		t.publish(c)
	}
	t.publish(msg)
}

// threadLocked returns a thread's log, creating it and evicting the oldest
// touched past maxThreads. The caller holds t.mu.
func (t *Transcripts) threadLocked(thread string) *threadLog {
	log := t.threads[thread]
	if log != nil {
		return log
	}
	log = &threadLog{}
	t.threads[thread] = log
	t.order = append(t.order, thread)
	for len(t.order) > maxThreads {
		delete(t.threads, t.order[0])
		t.order = t.order[1:]
	}
	return log
}

// Thread returns a copy of one thread's buffer, marking long-unconfirmed local
// messages so the UI can say so rather than spinning forever.
func (t *Transcripts) Thread(thread string) []contract.Message {
	t.mu.Lock()
	defer t.mu.Unlock()
	log := t.threads[thread]
	if log == nil {
		return nil
	}
	out := make([]contract.Message, len(log.messages))
	copy(out, log.messages)
	for i := range out {
		if out[i].Pending && domain.OlderThan(out[i].At, pendingTTL) {
			out[i].Pending = false
			out[i].Kind = contract.MsgLocal
		}
	}
	return out
}

// Archive marks a thread closed, keeping its transcript for this console
// session. Idempotent: close-topic ops are at-least-once.
func (t *Transcripts) Archive(thread string) {
	t.mu.Lock()
	log := t.threadLocked(thread)
	already := log.archived
	log.archived = true
	t.mu.Unlock()
	if already {
		return
	}
	t.Append(contract.Message{
		ID: "archived:" + thread, Thread: thread, Kind: contract.MsgAgent,
		Text: "🗄 Conversation closed — this thread is archived.", At: domain.NowRFC3339(),
	}, false)
}

// Reopen clears a thread's archived flag, because the conversation it belongs to
// came back. UI STATE ONLY: the reopen announcement is the manager's, fanned to
// every bound thread and arriving here as an ordinary send. Idempotent, and
// silent for a thread that was never archived.
func (t *Transcripts) Reopen(thread string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if log := t.threads[thread]; log != nil {
		log.archived = false
	}
}

// Archived reports whether a thread has been closed.
func (t *Transcripts) Archived(thread string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	log := t.threads[thread]
	return log != nil && log.archived
}

// Subscribe streams appended messages.
func (t *Transcripts) Subscribe() (<-chan contract.Message, func()) {
	t.subMu.Lock()
	defer t.subMu.Unlock()
	id := t.nextID
	t.nextID++
	ch := make(chan contract.Message, subscriberBuffer)
	t.subs[id] = ch
	return ch, func() {
		t.subMu.Lock()
		defer t.subMu.Unlock()
		if cur, ok := t.subs[id]; ok {
			delete(t.subs, id)
			close(cur)
		}
	}
}

func (t *Transcripts) publish(msg contract.Message) {
	t.subMu.Lock()
	defer t.subMu.Unlock()
	for _, ch := range t.subs {
		select {
		case ch <- msg:
		default: // slow browser: the transcript is an overlay, dropping is safe
		}
	}
}
