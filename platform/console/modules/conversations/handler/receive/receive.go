// Package receive is the conversations module's use case for an op the manager
// addressed to the console channel: apply it to the live transcripts. It
// implements contract.OpReceiver, the one door the channel adapter hands ops to.
//
// A received op is NEVER posted back inbound. Outbound (ops) and inbound
// (signals) meet only in the browser, where a human typed something.
package receive

import (
	"context"
	"errors"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/domain"
)

// Transcripts is the live buffer an op is applied to.
type Transcripts interface {
	FirstSight(opID string) bool
	ConfirmLocal(thread, sender, record string) bool
	Append(msg contract.Message, confirmPending bool)
	Archive(thread string)
	Reopen(thread string)
}

// Vocabulary is told the manager's vocabulary revision.
type Vocabulary interface {
	NoteRevision(revision string)
}

// Handler implements contract.OpReceiver.
type Handler struct {
	transcripts Transcripts
	vocabulary  Vocabulary
}

var _ contract.OpReceiver = (*Handler)(nil)

// New builds the handler.
func New(t Transcripts, v Vocabulary) *Handler { return &Handler{transcripts: t, vocabulary: v} }

// NoteVocabularyRevision forwards the stream's revision to the vocabulary.
func (h *Handler) NoteVocabularyRevision(revision string) { h.vocabulary.NoteRevision(revision) }

// ReceiveOp applies one op. It is idempotent by op id, so a redelivered op
// renders exactly once, and an op it cannot apply is an error the adapter logs.
func (h *Handler) ReceiveOp(_ context.Context, op contract.Op) error {
	switch op.Kind {
	case contract.OpEnsureTopic:
		return h.ensureTopic(op)
	case contract.OpSend:
		return h.send(op)
	case contract.OpDeleteConversation:
		return h.deleteConversation(op)
	case contract.OpCloseTopic:
		return h.closeTopic(op)
	}
	return errors.New("unknown op kind " + op.Kind)
}

// ensureTopic: the manager assigns the thread's id and nothing travels back. A
// REOPEN arrives as an ordinary ensure-topic and this console's thread id is
// deterministic, so the reopened conversation lands in the thread it already
// had; clearing the archived flag is what makes it typeable again. The reopen
// ANNOUNCEMENT is the manager's own, arriving as an ordinary send.
func (h *Handler) ensureTopic(op contract.Op) error {
	if op.ThreadID == nil || *op.ThreadID == "" {
		return errors.New("ensure-topic carries no thread id")
	}
	h.transcripts.Reopen(*op.ThreadID)
	return nil
}

func (h *Handler) send(op contract.Op) error {
	if op.Message == nil {
		return errors.New("send without a message")
	}
	h.appendOp(op, sendThread(op))
	return nil
}

// deleteConversation needs a threadId: with none there is no thread to archive
// and nowhere to put the tombstone, and completing it silently would read as
// handled. The CR is about to vanish but the transcript stays for this console
// session with the tombstone at the end, archived so nothing offers to reply.
func (h *Handler) deleteConversation(op contract.Op) error {
	if op.ThreadID == nil {
		return errors.New("delete-conversation requires a threadId")
	}
	if op.Message != nil {
		h.appendOp(op, *op.ThreadID)
	}
	h.transcripts.Archive(*op.ThreadID)
	return nil
}

func (h *Handler) closeTopic(op contract.Op) error {
	if op.ThreadID == nil {
		return errors.New("close-topic requires a threadId")
	}
	h.transcripts.Archive(*op.ThreadID)
	return nil
}

// sendThread names the thread a send op lands in. A channel-level notice with no
// thread (an /agents reply) is parked on the channel's own pseudo-thread so it
// is still visible, and the channel feed serves it back.
func sendThread(op contract.Op) string {
	if op.ThreadID != nil && *op.ThreadID != "" {
		return *op.ThreadID
	}
	return "channel:" + op.Channel
}

// appendOp records one incoming `send`. A viewer displays nothing it was not
// sent, so a message typed here comes back as a relay whose origin is this
// channel; it CONFIRMS the bubble already on screen rather than becoming a
// second one.
func (h *Handler) appendOp(op contract.Op, thread string) {
	if !h.transcripts.FirstSight(op.ID) {
		return
	}
	m := op.Message
	kind, sender := domain.TranscriptKind(m, op.Channel)
	// Coordination plumbing, a member's result reaching its parent or the task
	// `invoke` handed down, is never a card for a human here: the console builds
	// a RICHER view of the same exchange from the member's own conversation.
	if kind == contract.MsgSignal && m.OriginKind == kernel.OriginMember {
		return
	}
	text := domain.Render(m)
	record := domain.InputIDOf(op.ID)
	if kind == contract.MsgLocal {
		// Rendered plain: the relay prefix names a speaker for somebody else's
		// words, and these are the words of the person reading this thread.
		text = m.Body
		if h.transcripts.ConfirmLocal(thread, sender, record) {
			return
		}
	}
	h.transcripts.Append(contract.Message{
		ID: op.ID, Thread: thread, Kind: kind, Sender: sender, Text: text, At: domain.NowRFC3339(),
		Choices: m.Choices, Payload: domain.SignalPayload(m), Severity: domain.SignalSeverity(m),
		RecordID: record, RunID: domain.RunIDOf(op.ID),
	}, kind == contract.MsgAck || kind == contract.MsgRelay)
}
