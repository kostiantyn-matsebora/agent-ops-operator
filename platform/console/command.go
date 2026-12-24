// command.go: the console's FOURTH identity, over /command/* (conversation-
// commands, design D-a/D-b/D-g of channel-output-only). Close, reopen,
// delete, reset-context and the read-mark batch move here from the
// /channel/* verbs they replace: reach is the credential alone now (design
// D-b), never a channel binding, so none of these touch PrimaryChannel the
// way the verbs they replace did.
//
// The credential itself is projected the SAME way uiToken/readerSalt are
// (adapter.go's adoptProjectedCredentials/refreshChannels): a Channel
// credential key (`commandToken`), never a static env var — a ChannelAdapter
// CR carries no env of its own, so the chart gives the console its copy of
// the manager's COMMAND_TOKEN through the same per-channel projection every
// other console-specific setting uses (chart/templates/console.yaml,
// credentialKeys). Its absence is a normal, reportable state — one connected
// upgrade before commandAuth's own Secret exists — never an error: every
// read still serves, and every command this file exposes answers
// errNoCommandCredential instead of attempting the call.
package main

import (
	"context"
	"net/url"
)

// errNoCommandCredential names why a command could not be sent (design
// D-g). The API layer turns it into "unavailable" rather than a generic
// failure, and never attempts the call in the first place once the browser
// has been told so via /api/session.
var errNoCommandCredential = &consoleError{"this console holds no command credential yet"}

// CommandAvailable reports whether this console currently holds the
// /command/* credential — a RUNTIME fact, not a startup one: the Channel
// credential projecting it can arrive after this pod has already started.
func (a *Adapter) CommandAvailable() bool {
	return a.CommandToken() != ""
}

// CommandToken returns the currently projected /command/* credential, or ""
// when none has reached this console yet.
func (a *Adapter) CommandToken() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.commandToken
}

// commandResponse is every single-conversation /command/* verb's shared 202
// shape (the manager's command.go: handleCommandClose/Reopen/Delete/
// ResetContext).
type commandResponse struct {
	OK           bool     `json:"ok"`
	InvocationID string   `json:"invocationId,omitempty"`
	TaskIDs      []string `json:"taskIds,omitempty"`
}

// command posts one single-conversation /command/* verb, attributed to
// actor. Reach is the credential alone (design D-b) — no channel lookup, no
// binding check, the whole install — unlike the /channel/* verbs these
// replace.
func (a *Adapter) command(ctx context.Context, verb, conversation, actor string) error {
	if !a.CommandAvailable() {
		return errNoCommandCredential
	}
	var out commandResponse
	_, err := a.cmdMgr.Do(ctx, "POST",
		"/command/conversations/"+url.PathEscape(conversation)+"/"+verb,
		map[string]any{"actor": actor}, &out)
	return err
}

// Close ends a conversation through the command credential (design D-g) —
// the only external close verb now, replacing the typed "/close" this
// console used to post on its own console thread.
func (a *Adapter) Close(ctx context.Context, conversation, actor string) error {
	return a.command(ctx, "close", conversation, actor)
}

// Reopen brings a closed conversation back to Idle.
func (a *Adapter) Reopen(ctx context.Context, conversation, actor string) error {
	return a.command(ctx, "reopen", conversation, actor)
}

// Delete reclaims a conversation the manager has already closed.
func (a *Adapter) Delete(ctx context.Context, conversation, actor string) error {
	return a.command(ctx, "delete", conversation, actor)
}

// ResetContext clears a conversation's stored runtime context.
func (a *Adapter) ResetContext(ctx context.Context, conversation, actor string) error {
	return a.command(ctx, "reset-context", conversation, actor)
}

// CommandReadEntry mirrors /command/conversations/read's own entry shape
// (the manager's commandReadEntry): conversation and channel named
// directly, no threadId to resolve first the way /channel/read needed one.
type CommandReadEntry struct {
	Conversation string `json:"conversation"`
	Channel      string `json:"channel"`
	ReadAt       string `json:"readAt"`
	// Reader is the OPAQUE key of whoever read it — a salted hash, never an
	// identity. Empty reports the channel-wide mark.
	Reader string `json:"reader,omitempty"`
	// Rewind asks "mark unread" rather than the ordinary monotonic advance.
	Rewind bool `json:"rewind,omitempty"`
}

// CommandReadOutcome mirrors the manager's matching commandReadOutcome.
type CommandReadOutcome struct {
	Conversation string `json:"conversation"`
	Channel      string `json:"channel"`
	Reader       string `json:"reader,omitempty"`
	Outcome      string `json:"outcome"`
	Reason       string `json:"reason,omitempty"`
}

// ReadMarks reports a batch of read/unread marks over the command surface
// — the console's replacement for /channel/read, addressing each entry by
// conversation and channel directly rather than a threadId it would
// otherwise have to resolve first.
func (a *Adapter) ReadMarks(ctx context.Context, actor string, reads []CommandReadEntry) ([]CommandReadOutcome, error) {
	if !a.CommandAvailable() {
		return nil, errNoCommandCredential
	}
	var out struct {
		Results []CommandReadOutcome `json:"results"`
	}
	_, err := a.cmdMgr.Do(ctx, "POST", "/command/conversations/read",
		map[string]any{"actor": actor, "reads": reads}, &out)
	return out.Results, err
}
