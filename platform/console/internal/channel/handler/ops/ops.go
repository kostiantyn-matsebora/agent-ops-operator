// Package ops is the console channel adapter's one use case for an op it was
// offered: hand it to the conversations module once, then acknowledge it once.
//
// It never writes to the manager except the acknowledgement. In particular it
// never posts an op back inbound: an op the channel side renders must not return
// as a signal (ADA-5).
package ops

import (
	"context"
	"fmt"
	"log"
	"sync"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/channel/contract"
	conversations "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

// seenCapacity bounds how many op ids the handler remembers. The manager
// re-offers only what it was never acknowledged, so the window that matters is
// the few ops around a dropped connection; this is far beyond it.
const seenCapacity = 8192

// Acker acknowledges one op to the manager.
type Acker interface {
	AckOp(ctx context.Context, adapter, id string) error
}

// Handler hands each op to the conversations module and acknowledges it.
type Handler struct {
	adapter  string
	receiver conversations.OpReceiver
	acker    Acker

	mu   sync.Mutex
	seen map[string]*state
	ring []string // insertion order, for eviction
}

// state is what the handler knows of one op id.
type state struct {
	handedOver bool
	acked      bool
}

// New builds the handler for the adapter named adapter.
func New(adapter string, receiver conversations.OpReceiver, acker Acker) *Handler {
	return &Handler{adapter: adapter, receiver: receiver, acker: acker, seen: map[string]*state{}}
}

// NoteVocabularyRevision forwards the manager's vocabulary revision.
func (h *Handler) NoteVocabularyRevision(revision string) {
	h.receiver.NoteVocabularyRevision(revision)
}

// Handle processes one offered op.
//
// An op the module could not apply is logged and still acknowledged: the manager
// keeps nothing to redeliver for it, and a replay would fail the same way. A
// failed acknowledgement is returned, which drops the connection, so the
// reconnect is offered the op again; the second offer is then NOT handed over a
// second time, only acknowledged. An op already acknowledged is not acknowledged
// again. Handle is called from the one goroutine reading the stream, never
// concurrently.
func (h *Handler) Handle(ctx context.Context, op *contract.Op) error {
	st := h.stateOf(op.ID)
	if !st.handedOver {
		if err := h.receiver.ReceiveOp(ctx, toConversationOp(op)); err != nil {
			log.Printf("op %s (%s): %v", op.ID, op.Kind, err)
		}
		st.handedOver = true
	}
	if st.acked {
		return nil
	}
	if err := h.acker.AckOp(ctx, h.adapter, op.ID); err != nil {
		return fmt.Errorf("acknowledge op %s: %w", op.ID, err)
	}
	st.acked = true
	return nil
}

func (h *Handler) stateOf(id string) *state {
	h.mu.Lock()
	defer h.mu.Unlock()
	if st, ok := h.seen[id]; ok {
		return st
	}
	if len(h.ring) >= seenCapacity {
		delete(h.seen, h.ring[0])
		h.ring = h.ring[1:]
	}
	st := &state{}
	h.seen[id] = st
	h.ring = append(h.ring, id)
	return st
}

func toConversationOp(op *contract.Op) conversations.Op {
	out := conversations.Op{ID: op.ID, Channel: op.Channel, Conversation: op.Conversation, Kind: op.Kind, ThreadID: op.ThreadID}
	if m := op.Message; m != nil {
		msg := conversations.OpMessage{
			Kind: m.Kind, Body: m.Body, Pipeline: m.Pipeline, Source: m.Source, Title: m.Title, Labels: m.Labels,
			Severity: m.Severity, InputRef: m.InputRef, OriginKind: m.OriginKind, Origin: m.Origin, Sender: m.Sender,
			Status: m.Status, Level: m.Level, InReplyTo: m.InReplyTo,
		}
		for _, c := range m.Choices {
			msg.Choices = append(msg.Choices, conversations.OpChoice{Label: c.Label, Command: c.Command})
		}
		out.Message = &msg
	}
	return out
}
