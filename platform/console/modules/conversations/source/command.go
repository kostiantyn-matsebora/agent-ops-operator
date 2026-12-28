// Package source is the conversations module's client for the manager's
// command surface, /command/*. It authenticates with the command credential
// alone: reach is the credential, never a channel binding.
package source

import (
	"context"
	"net/http"
	"net/url"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

const (
	conversationPath = "/command/conversations/"
	readPath         = "/command/conversations/read"
)

// Command talks to /command/*.
type Command struct {
	mgr *core.Manager
}

// NewCommand builds the client over a manager client whose credential is the
// command credential, resolved fresh on every call (core.Manager.WithTokenFunc),
// since it can reach the pod after the process started.
func NewCommand(mgr *core.Manager) *Command { return &Command{mgr: mgr} }

// Post sends one single-conversation verb, attributed to actor.
func (c *Command) Post(ctx context.Context, verb, conversation, actor string) error {
	var out struct {
		OK bool `json:"ok"`
	}
	_, err := c.mgr.Do(ctx, http.MethodPost, conversationPath+url.PathEscape(conversation)+"/"+verb,
		map[string]any{"actor": actor}, &out)
	return err
}

type readEntry struct {
	Conversation string `json:"conversation"`
	Channel      string `json:"channel"`
	ReadAt       string `json:"readAt"`
	Reader       string `json:"reader,omitempty"`
	Rewind       bool   `json:"rewind,omitempty"`
}

type readOutcome struct {
	Conversation string `json:"conversation"`
	Channel      string `json:"channel"`
	Reader       string `json:"reader,omitempty"`
	Outcome      string `json:"outcome"`
	Reason       string `json:"reason,omitempty"`
}

// MarkRead reports a batch of read or unread marks, addressing each entry by
// conversation and channel directly.
func (c *Command) MarkRead(ctx context.Context, actor string, marks []contract.ReadMark) ([]contract.ReadOutcome, error) {
	reads := make([]readEntry, 0, len(marks))
	for _, m := range marks {
		reads = append(reads, readEntry{Conversation: m.Conversation, Channel: m.Channel, ReadAt: m.ReadAt, Reader: m.Reader, Rewind: m.Rewind})
	}
	var out struct {
		Results []readOutcome `json:"results"`
	}
	if _, err := c.mgr.Do(ctx, http.MethodPost, readPath, map[string]any{"actor": actor, "reads": reads}, &out); err != nil {
		return nil, err
	}
	results := make([]contract.ReadOutcome, 0, len(out.Results))
	for _, r := range out.Results {
		results = append(results, contract.ReadOutcome{Conversation: r.Conversation, Channel: r.Channel, Reader: r.Reader, Outcome: r.Outcome, Reason: r.Reason})
	}
	return results, nil
}
