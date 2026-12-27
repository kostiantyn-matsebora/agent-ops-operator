// Package source is the console signal adapter's client for its one upstream,
// the manager's POST /signal/inbound.
package source

import (
	"context"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/managerclient"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/signal/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/signal/domain"
)

const inboundPath = "/signal/inbound"

// Inbound posts chat signals using the console's SIGNAL identity — a second
// token in the same pod, never the channel one. The two surfaces validate
// against different lists, so the wrong token fails with 401 instead of
// silently working.
type Inbound struct {
	mgr    *core.Manager
	source string
	// probe is the signal-contract client. It owns the COMPAT-7 version
	// knowledge: every /signal/* response it reads records the manager's
	// X-Agentops-Signal-Contract, and ReadyForReplies answers from that.
	probe *managerclient.Manager
}

// NewInbound builds the client over a manager client already authenticated as
// the signal identity.
func NewInbound(mgr *core.Manager, source string) *Inbound {
	return &Inbound{
		mgr:    mgr,
		source: source,
		probe:  managerclient.NewManager(mgr.BaseURL, mgr.Token),
	}
}

// Source names the SignalSource the console originates from.
func (i *Inbound) Source() string { return i.source }

// ReadyForReplies is COMPAT-7's gate: false until a /signal/* response has
// named contract 2.7.0 or later. An older manager ignores conversationId and
// would open a fresh conversation instead of joining the one named. With
// nothing seen yet it asks the manager once through GET /signal/sources, the
// same poll every other signal adapter learns the version from — a reply must
// not wait for an unrelated start.
func (i *Inbound) ReadyForReplies(ctx context.Context) bool {
	if i.probe.ReadyForReplies() {
		return true
	}
	if _, err := i.probe.Sources(ctx, i.source); err != nil {
		return false
	}
	return i.probe.ReadyForReplies()
}

// response is the manager's /signal/inbound answer. reason carries the drop
// explanation — the Wired=False text for an unclaimed source.
type response struct {
	Queued        int    `json:"queued"`
	Conversations int    `json:"conversations"`
	Reason        string `json:"reason,omitempty"`
}

// Post sends one signal and returns the manager's drop reason, if any. A 404
// and a 409 come back as the contract's typed errors; anything else is wrapped
// with the request it belongs to.
func (i *Inbound) Post(ctx context.Context, s domain.Signal) (reason string, err error) {
	item := map[string]any{
		"initiationId": s.InitiationID,
		"kind":         domain.KindChat,
		"payload":      s.Payload,
		"reader":       s.Reader,
		"labels":       s.Labels,
	}
	// Present only on a reply: an unaddressed start must stay unaddressed.
	if s.ConversationID != "" {
		item["conversationId"] = s.ConversationID
	}
	if s.SignalID != "" {
		item["signalId"] = s.SignalID
	}
	// A reply's answer carries nothing the caller needs, and a body that fails
	// to decode after the manager accepted it must not read as "nothing was
	// posted": a retry would send the message twice.
	var out response
	var into any = &out
	if s.ConversationID != "" {
		into = nil
	}
	code, err := i.mgr.Do(ctx, http.MethodPost, inboundPath, map[string]any{
		"source":  i.source,
		"signals": []map[string]any{item},
	}, into)
	switch {
	case code == http.StatusNotFound:
		return "", wrap(contract.ErrNotFound, err)
	case code == http.StatusConflict:
		return "", wrap(contract.ErrConflict, err)
	case err != nil:
		return "", err
	}
	return out.Reason, nil
}

// wrap keeps the typed sentinel matchable with errors.Is and the manager's own
// words in the message.
func wrap(sentinel, cause error) error {
	if cause == nil {
		return sentinel
	}
	return &typed{sentinel: sentinel, cause: cause}
}

type typed struct {
	sentinel error
	cause    error
}

func (e *typed) Error() string   { return e.sentinel.Error() + ": " + e.cause.Error() }
func (e *typed) Unwrap() []error { return []error{e.sentinel, e.cause} }
