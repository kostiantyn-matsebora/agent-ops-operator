//go:build conformance

// replylane.go extends FakeManager with the two surfaces channel-output-only
// added for a reply-carrying adapter — GET /signal/threads and the
// addressed-reply half of POST /signal/inbound — plus the five retired
// /channel/* routes' 410 shape and the new /command/* surface. It mirrors
// internal/httpapi's own resolveReply/handleSignalThreads/command.go
// table-for-table (same four-step order, same drop-reason strings, same
// retired-route bodies) so a conformance scenario here is sensitive to the
// exact rule it names, not an approximation of it.
package conformance

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// threadEntry is one GET /signal/threads answer. An empty CorrelationID
// means the conversation predates correlation ids (409), mirroring
// handleSignalThreads' own distinction.
type threadEntry struct {
	ConversationID string
	CorrelationID  string
}

// retiredRoute answers one of the five routes channel-output-only retired
// (design D-f), 410 naming its replacement — mirroring
// internal/httpapi/server.go's retiredChannelRoute. method+path key the
// RetiredHits counter so a scenario can assert a channel adapter under test
// never reaches one of these again.
func (f *FakeManager) retiredRoute(key, errMsg, replacement string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.retiredHits[key]++
		f.mu.Unlock()
		writeJSON(w, 410, map[string]string{"error": errMsg, "replacement": replacement})
	}
}

// RetiredHits reports how many times the named retired route (its
// registration key, e.g. "POST /channel/inbound") was called.
func (f *FakeManager) RetiredHits(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.retiredHits[key]
}

// ---- /command/* ------------------------------------------------------------

// commandAuth guards /command/* exactly as the real manager's own commandAuth
// does: 503 while CommandToken is unset, 401 for anything else wrong.
func (f *FakeManager) commandAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		token := f.CommandToken
		f.mu.Unlock()
		if token == "" {
			writeJSON(w, 503, map[string]string{"error": "command auth not configured"})
			return
		}
		if strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") != token {
			writeJSON(w, 401, map[string]string{"error": "unauthorized"})
			return
		}
		next(w, r)
	}
}

// commandBody mirrors internal/httpapi/command.go's own commandBody: actor
// is required on every command, and conversationId is an optional
// precondition this fake does not need to enforce for conformance purposes.
type commandBody struct {
	Actor          string `json:"actor"`
	ConversationID string `json:"conversationId,omitempty"`
}

// handleCommandVerb serves one of the four single-conversation /command/*
// verbs (close, reopen, delete, reset-context): record the call, refuse a
// missing actor with 400 exactly as the real manager does, else answer 202
// — a converted verb, accepted and run later, with nothing left to run here.
func (f *FakeManager) handleCommandVerb(verb string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var in commandBody
		_ = json.Unmarshal(body, &in)
		if in.Actor == "" {
			writeJSON(w, 400, map[string]string{"error": "actor is required: 1 to 256 printable bytes, no control characters"})
			return
		}
		f.mu.Lock()
		f.commandRequests = append(f.commandRequests, CommandRequest{
			Verb: verb, Conversation: r.PathValue("name"), Actor: in.Actor, ConversationID: in.ConversationID,
		})
		f.mu.Unlock()
		writeJSON(w, 202, map[string]any{"ok": true, "invocationId": "fake-invocation", "taskIds": []string{}})
	}
}

// handleCommandRead serves POST /command/conversations/read: every entry
// marks as outcome "marked" — this fake stands for READ-1..6's observable
// shape, not its per-entry edge cases, which are pinned at the manager's own
// unit level (internal/httpapi/command_test.go).
func (f *FakeManager) handleCommandRead(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var in struct {
		Actor string `json:"actor"`
		Reads []struct {
			Conversation string `json:"conversation"`
			Channel      string `json:"channel"`
		} `json:"reads"`
	}
	_ = json.Unmarshal(body, &in)
	if in.Actor == "" {
		writeJSON(w, 400, map[string]string{"error": "actor is required: 1 to 256 printable bytes, no control characters"})
		return
	}
	results := make([]map[string]any, 0, len(in.Reads))
	f.mu.Lock()
	for _, e := range in.Reads {
		f.commandRequests = append(f.commandRequests, CommandRequest{Verb: "read", Conversation: e.Conversation, Actor: in.Actor})
		results = append(results, map[string]any{"conversation": e.Conversation, "channel": e.Channel, "outcome": "marked"})
	}
	f.mu.Unlock()
	writeJSON(w, 200, map[string]any{"results": results, "marked": len(results), "skipped": 0, "failed": 0})
}

// CommandRequests returns every /command/* call this fake has seen, in order.
func (f *FakeManager) CommandRequests() []CommandRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]CommandRequest{}, f.commandRequests...)
}

// SetCommandToken sets the credential /command/* requires — unset (the
// default) answers every call 503, mirroring an install with no
// COMMAND_TOKEN configured.
func (f *FakeManager) SetCommandToken(token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.CommandToken = token
}

// ---- GET /signal/threads ----------------------------------------------------

// threadKey is SetThread's/handleSignalThreads' shared lookup key.
func threadKey(channel, threadID string) string { return channel + "\x00" + threadID }

// SetThread registers a known, repliable thread: GET /signal/threads answers
// both ids (design D-d(4)).
func (f *FakeManager) SetThread(channel, threadID, conversationID, correlationID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.threads[threadKey(channel, threadID)] = threadEntry{ConversationID: conversationID, CorrelationID: correlationID}
}

// SetThreadNoCorrelation registers a thread whose conversation predates
// correlation ids: GET /signal/threads answers 409 (design D-d(4)).
func (f *FakeManager) SetThreadNoCorrelation(channel, threadID, conversationID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.threads[threadKey(channel, threadID)] = threadEntry{ConversationID: conversationID}
}

// handleSignalThreads mirrors internal/httpapi/signals.go's
// handleSignalThreads: 400 on a missing parameter, 404 for an unknown
// thread, 409 for one whose conversation holds no correlation id, 200 with
// exactly the two ids otherwise.
func (f *FakeManager) handleSignalThreads(w http.ResponseWriter, r *http.Request) {
	channel := strings.TrimSpace(r.URL.Query().Get("channel"))
	threadID := strings.TrimSpace(r.URL.Query().Get("threadId"))
	if channel == "" || threadID == "" {
		writeJSON(w, 400, map[string]string{"error": "channel and threadId query parameters are both required"})
		return
	}
	f.mu.Lock()
	entry, ok := f.threads[threadKey(channel, threadID)]
	f.mu.Unlock()
	if !ok {
		writeJSON(w, 404, map[string]string{"error": fmt.Sprintf("no thread %q known on channel %q", threadID, channel)})
		return
	}
	if entry.CorrelationID == "" {
		writeJSON(w, 409, map[string]string{"error": "conversation predates correlation ids"})
		return
	}
	writeJSON(w, 200, map[string]string{"conversationId": entry.ConversationID, "correlationId": entry.CorrelationID})
}

// ---- the addressed-reply lane -----------------------------------------------

// convChannelRefs reads the bound channel names off a /state/conversations-
// shaped record's spec.channelRefs ([]{"name": ...}), the same shape
// SetConversation's callers already build.
func convChannelRefs(rec map[string]any) []string {
	spec, _ := rec["spec"].(map[string]any)
	refs, _ := spec["channelRefs"].([]any)
	out := make([]string, 0, len(refs))
	for _, raw := range refs {
		if m, ok := raw.(map[string]any); ok {
			if name, ok := m["name"].(string); ok {
				out = append(out, name)
			}
		}
	}
	return out
}

func convCorrelationID(rec map[string]any) string {
	spec, _ := rec["spec"].(map[string]any)
	v, _ := spec["correlationId"].(string)
	return v
}

func convPhase(rec map[string]any) string {
	status, _ := rec["status"].(map[string]any)
	v, _ := status["phase"].(string)
	return v
}

func containsStr(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// evaluateReplyLocked applies signal-adapter-contract's four-step validation
// plus the coordination-loop self-input guard, in the exact order
// internal/httpapi/replysignal.go's resolveReply does (design D-i): unknown,
// mismatch, self-input, closed, not-bound. f.mu must already be held. An
// empty reason means every step passed and name is safe to append to.
func (f *FakeManager) evaluateReplyLocked(conversationID, initiationID, channel string) (name, reason string) {
	name, ok := f.convsByID[conversationID]
	if !ok {
		return "", ReplyDropConversationUnknown
	}
	rec := f.convs[name]
	if convCorrelationID(rec) != initiationID {
		return "", ReplyDropCorrelationMismatch
	}
	if channel == name {
		return "", ReplyDropSelfInput
	}
	if convPhase(rec) == "Closed" {
		return name, ReplyDropConversationClosed
	}
	if !containsStr(convChannelRefs(rec), channel) {
		return "", ReplyDropChannelNotBound
	}
	return name, ""
}

// applyReplyLaneLocked is handleSignalInbound's own branch for every signal
// in an accepted post: an addressed one (conversationId set) runs
// evaluateReplyLocked and, once it clears, is appended and relayed to every
// OTHER bound channel (echo exclusion, design D-d(2)); an unaddressed one is
// silently withheld while cooldownBlocking holds for its source (design
// D-d(1)'s contrasting case — a reply is exempt, this is not). f.mu must
// already be held.
func (f *FakeManager) applyReplyLaneLocked(post SignalPost) {
	for _, sig := range post.Signals {
		cidRaw, hasCID := sig["conversationId"]
		cid, _ := cidRaw.(string)
		if !hasCID || cid == "" {
			if f.cooldownBlocking[post.Source] {
				f.cooldownDrops[post.Source]++
			}
			continue
		}
		initiationID, _ := sig["initiationId"].(string)
		labels, _ := sig["labels"].(map[string]any)
		channel, _ := labels["agentops.dev/channel"].(string)
		payload, _ := sig["payload"].(string)
		name, reason := f.evaluateReplyLocked(cid, initiationID, channel)
		if reason != "" {
			f.replyDrops = append(f.replyDrops, ReplyDrop{ConversationID: cid, Reason: reason})
			continue
		}
		f.convInputs[name] = append(f.convInputs[name], payload)
		for _, bound := range convChannelRefs(f.convs[name]) {
			if bound != channel {
				f.relayed[name] = append(f.relayed[name], bound)
			}
		}
	}
}

// SetCooldownBlocking marks whether an UNADDRESSED signal from source is
// currently withheld, simulating the source's own cooldown window (design
// D-d(1)) without reimplementing its real time-based math — the one bit
// this lane needs is that an ADDRESSED reply from the same source is always
// exempt, never this flag.
func (f *FakeManager) SetCooldownBlocking(source string, blocking bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cooldownBlocking[source] = blocking
}

// CooldownDrops reports how many unaddressed signals from source
// SetCooldownBlocking silently withheld.
func (f *FakeManager) CooldownDrops(source string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cooldownDrops[source]
}

// ReplyDrops returns every addressed reply this fake's validation refused,
// in order.
func (f *FakeManager) ReplyDrops() []ReplyDrop {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ReplyDrop{}, f.replyDrops...)
}

// ConvInputs returns every reply payload accepted onto conversation name, in
// order — the fake's stand-in for the real Conversation record's Inputs.
func (f *FakeManager) ConvInputs(name string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.convInputs[name]...)
}

// RelayedTo returns the ordered list of channels an accepted reply on
// conversation name was relayed to — every bound channel except the one
// that carried it (echo exclusion, design D-d(2)).
func (f *FakeManager) RelayedTo(name string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.relayed[name]...)
}
