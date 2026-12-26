package handler

import (
	"context"
	"errors"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
)

// Deliver is the adapter-facing half of the delivery contract: get (the
// queue's Read, served at the HTTP edge), ack and done. Each is a thin
// translation between the contract's plain data and the queue.
type Deliver struct {
	Queue *OpQueue
}

// Acknowledge hands one offered op over to the adapter that read it. A refusal
// is a typed contract error: the code says which of the three ways it failed.
func (h *Deliver) Acknowledge(ctx context.Context, c contract.AcknowledgeOp) (contract.OpAcknowledged, error) {
	receipt, err := h.Queue.Acknowledge(ctx, c.Adapter, c.ID)
	if err != nil {
		return contract.OpAcknowledged{}, ackRefusal(err)
	}
	reply := contract.OpAcknowledged{Consumed: receipt.Consumed}
	if !receipt.Consumed {
		reply.DeliveryTTLSeconds = int(receipt.TTL.Round(time.Second).Seconds())
	}
	return reply, nil
}

// ackRefusal maps an acknowledgement failure to its recorded refusal.
func ackRefusal(err error) *cqrs.Error {
	switch {
	case errors.Is(err, ErrOpGone):
		return &cqrs.Error{Code: cqrs.CodeNotFound, Detail: err.Error()}
	case errors.Is(err, ErrOpNotOffered):
		return &cqrs.Error{Code: cqrs.CodeConflict, Detail: err.Error()}
	default:
		return &cqrs.Error{Code: cqrs.CodeUnavailable, Detail: err.Error()}
	}
}

// Complete records an acknowledged op's outcome. Duplicate completions are
// legal (at-least-once), so it always succeeds.
func (h *Deliver) Complete(ctx context.Context, c contract.CompleteOp) (contract.OpCompleted, error) {
	h.Queue.Complete(ctx, c.ID, domain.OpResult{ThreadID: c.ThreadID, Error: c.Error})
	return contract.OpCompleted{}, nil
}
