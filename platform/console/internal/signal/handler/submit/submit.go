// Package submit is the console signal adapter's one use case: turn a person's
// typed message into a signal and post it. It holds no rule of its own; the
// rules are in domain.
package submit

import (
	"context"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/signal/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/signal/domain"
)

// Poster is what the handler needs of its upstream.
type Poster interface {
	Source() string
	Post(ctx context.Context, s domain.Signal) (reason string, err error)
	// ReadyForReplies is COMPAT-7's gate: false until a /signal/* response
	// has named contract 2.7.0 or later. A reply is held back while false,
	// never sent as an unaddressed start.
	ReadyForReplies(ctx context.Context) bool
}

// Handler implements contract.Submitter. A nil Poster is the honest
// representation of "this console cannot start conversations": every call then
// answers ErrNoIdentity and the UI says why.
type Handler struct {
	poster Poster
	now    func() time.Time
}

var _ contract.Submitter = (*Handler)(nil)

// New builds the handler. now stamps freshly minted ids; nil uses the clock.
func New(poster Poster, now func() time.Time) *Handler {
	if now == nil {
		now = time.Now
	}
	return &Handler{poster: poster, now: now}
}

// Available reports whether a signal identity is held.
func (h *Handler) Available() bool { return h.poster != nil }

// Source names the SignalSource the console originates from, or "".
func (h *Handler) Source() string {
	if h.poster == nil {
		return ""
	}
	return h.poster.Source()
}

// Start posts the signal that opens a conversation.
func (h *Handler) Start(ctx context.Context, req contract.StartRequest) (contract.StartResult, error) {
	if h.poster == nil {
		return contract.StartResult{}, contract.ErrNoIdentity
	}
	sig, err := domain.NewStart(req, func() string { return domain.FreshInitiationID(h.now()) }, domain.FreshSignalID(h.now()))
	if err != nil {
		return contract.StartResult{}, err
	}
	reason, err := h.poster.Post(ctx, sig)
	if err != nil {
		return contract.StartResult{}, err
	}
	return contract.StartResult{DropReason: reason}, nil
}

// Reply posts a message into an existing conversation. The manager decides the
// rest asynchronously and answers 202 either way, so the only error this
// returns is "nothing was posted".
func (h *Handler) Reply(ctx context.Context, req contract.ReplyRequest) error {
	if h.poster == nil {
		return contract.ErrNoIdentity
	}
	if !h.poster.ReadyForReplies(ctx) {
		return contract.ErrManagerTooOld
	}
	sig, err := domain.NewReply(req, domain.FreshSignalID(h.now()))
	if err != nil {
		return err
	}
	_, err = h.poster.Post(ctx, sig)
	return err
}
