// Package command is the conversations module's use case for acting on a
// conversation: close, reopen, delete, reset the context and mark read or
// unread, each as a command to the manager attributed to a person.
package command

import (
	"context"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/domain"
)

// Upstream is what the handler needs of the manager's command surface.
type Upstream interface {
	Post(ctx context.Context, verb, conversation, actor string) error
	MarkRead(ctx context.Context, actor string, marks []contract.ReadMark) ([]contract.ReadOutcome, error)
}

// Handler implements contract.Commander.
type Handler struct {
	upstream Upstream
	token    func() string
}

var _ contract.Commander = (*Handler)(nil)

// New builds the handler. token reports the command credential currently held,
// "" when none has arrived; it is read on every call, never cached.
func New(upstream Upstream, token func() string) *Handler {
	return &Handler{upstream: upstream, token: token}
}

// Available reports whether the command credential has reached this pod.
func (h *Handler) Available() bool { return h.token() != "" }

// Act sends one action. An unattributable command is refused before any call is
// made, and so is one sent while no credential is held: a refused call would
// only round-trip to learn what the console already knows.
func (h *Handler) Act(ctx context.Context, action, conversation, actor string) error {
	verb, ok := domain.Verb(action)
	if !ok {
		return contract.ErrUnknownAction
	}
	if err := h.admit(actor); err != nil {
		return err
	}
	return h.upstream.Post(ctx, verb, conversation, actor)
}

// MarkRead reports read or unread marks on behalf of actor.
func (h *Handler) MarkRead(ctx context.Context, actor string, marks []contract.ReadMark) ([]contract.ReadOutcome, error) {
	if err := h.admit(actor); err != nil {
		return nil, err
	}
	return h.upstream.MarkRead(ctx, actor, marks)
}

func (h *Handler) admit(actor string) error {
	if actor == "" {
		return contract.ErrNoActor
	}
	if !h.Available() {
		return contract.ErrNoCommandCredential
	}
	return nil
}
