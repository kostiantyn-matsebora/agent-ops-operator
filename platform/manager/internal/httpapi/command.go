// The conversation-commands surface (openspec change channel-output-only,
// specs/conversation-commands/spec.md): close, reopen, delete, reset-context
// and one read batch, each ported from the /channel/* verb it replaces
// (server.go's handleConversationReopen/handleConversationDelete,
// contextreset.go's handleContextReset, channelread.go's handleChannelRead)
// onto commandAuth's fourth credential rather than a channel binding.
//
// Reach is the credential ALONE (design D-b): unlike reachConversation,
// there is no Channel lookup and no spec.channelRefs membership check here
// — a command caller is an operator application, not a channel with a
// thread to prove. Every single-conversation verb is a converted
// accept-and-process verb exactly like its /channel/* predecessor
// (accept.go's acceptAndEnqueue): the cheap reads below run inline, and the
// actual effect runs later on the "conv" queue (convtasks.go), unchanged.
// The read batch is the one exception, synchronous and per-entry outcome,
// exactly as /channel/read already is.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convtask"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// maxActorBytes bounds `actor` (conversation-commands requirement "Every
// command carries who acted"): 1 to 256 bytes.
const maxActorBytes = 256

// validActor reports whether a is a legal command actor: 1 to 256 bytes,
// printable, no control character. OPAQUE — the manager never parses,
// derives or verifies what it names, only that it is safe to store and log
// verbatim.
func validActor(a string) bool {
	if a == "" || len(a) > maxActorBytes {
		return false
	}
	for _, r := range a {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

const errActorInvalid = "actor is required: 1 to 256 printable bytes, no control characters"

// commandBody is what every single-conversation /command/* verb parses:
// actor, required on every command (design D-c), plus the optional
// conversationId precondition any of them may carry (design D-b) — a name
// can be reused, and a command aimed at one must not land on a stranger's
// life.
type commandBody struct {
	Actor          string `json:"actor"`
	ConversationID string `json:"conversationId,omitempty"`
}

// parseCommandBody reads and validates the shared envelope, refusing a
// malformed body or a missing/invalid actor with 400 before anything is
// enqueued (design D-c: "nothing SHALL be enqueued or written").
func parseCommandBody(w http.ResponseWriter, r *http.Request) (commandBody, bool) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	var in commandBody
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &in); err != nil {
			writeJSON(w, 400, map[string]string{"error": errInvalidJSON})
			return commandBody{}, false
		}
	}
	if !validActor(in.Actor) {
		writeJSON(w, 400, map[string]string{"error": errActorInvalid})
		return commandBody{}, false
	}
	return in, true
}

// staleConversationID answers 409 when wantID names a conversationId the
// caller last saw and it no longer matches gotID — the name was reused
// since. A caller naming none never triggers this.
func staleConversationID(w http.ResponseWriter, name, gotID, wantID string) bool {
	if wantID == "" || wantID == gotID {
		return false
	}
	writeJSON(w, 409, map[string]string{"error": fmt.Sprintf(
		"conversation %q is now %q, not %q — the name was reused since this caller last saw it",
		name, gotID, wantID)})
	return true
}

// commandConversation resolves name for the command surface (design D-b):
// reach is the credential alone, read off nothing the request supplies, so
// — unlike reachConversation's binding check for /channel/* — this is a
// plain Get. A live match only (conversation-identity Decision 5: a
// deletion-marked record answers as absent, same as a genuinely unknown
// name), and a conversationId the caller named is checked against the
// CURRENT id.
func (s *Server) commandConversation(w http.ResponseWriter, r *http.Request, name, wantID string) (*state.ConversationRecord, bool) {
	conv, _, err := s.Conversations.Get(r.Context(), state.Key(name))
	if err != nil || !conv.Live() {
		writeJSON(w, 404, map[string]string{"error": fmt.Sprintf("unknown conversation %q", name)})
		return nil, false
	}
	if staleConversationID(w, name, conv.ID, wantID) {
		return nil, false
	}
	return &conv, true
}

// handleCommandClose is POST /command/conversations/{name}/close — the only
// EXTERNAL close verb (design D-b): no channel route and no signal field
// closes a conversation. Already-Closed is refused immediately, a cheap
// read, same as handleConversationDelete's own already-closed-only check;
// everything else — the farewell, the cascade to live descendants, the
// teardown — is the SAME chat.Router.CloseConversation a typed `/close`
// calls (taskClose's own default branch), so a command close and a typed
// close are identical once performed.
func (s *Server) handleCommandClose(w http.ResponseWriter, r *http.Request) {
	in, ok := parseCommandBody(w, r)
	if !ok {
		return
	}
	conv, ok := s.commandConversation(w, r, r.PathValue("name"), in.ConversationID)
	if !ok {
		return
	}
	if conv.Phase == state.PhaseClosed {
		writeJSON(w, 409, map[string]string{"error": fmt.Sprintf("conversation %q is already Closed", conv.Name)})
		return
	}
	resp, err := s.acceptAndEnqueue(r.Context(), commandbus.SubmitRequest{
		Queue:     ConvQueue,
		CommandID: commandbus.CommandID("command-close:" + conv.Name + ":" + conv.ID + ":r" + strconv.Itoa(int(conv.Reopens))),
		Key:       commandbus.Key(conv.Name),
		Payload:   convtask.Payload{Verb: convtask.VerbClose, Conversation: conv.Name, Actor: in.Actor}.Encode(),
	})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 202, map[string]any{"ok": true, "invocationId": resp.InvocationID, "taskIds": resp.TaskIDs})
}

// handleCommandReopen is POST /command/conversations/{name}/reopen, ported
// from handleConversationReopen: the one cheap read accept keeps is
// resolving the conversation (and here, the conversationId precondition);
// "not Closed", "a successor is already open" and "a dangling ref" stay
// deferred into the task (design D-6: PRECONDITION_FAILED, terminal, never
// retried, surfaced on /state/tasks), exactly as they are for /channel/*.
func (s *Server) handleCommandReopen(w http.ResponseWriter, r *http.Request) {
	in, ok := parseCommandBody(w, r)
	if !ok {
		return
	}
	conv, ok := s.commandConversation(w, r, r.PathValue("name"), in.ConversationID)
	if !ok {
		return
	}
	resp, err := s.acceptAndEnqueue(r.Context(), commandbus.SubmitRequest{
		Queue:     ConvQueue,
		CommandID: commandbus.CommandID("command-reopen:" + conv.Name + ":" + conv.ID + ":r" + strconv.Itoa(int(conv.Reopens))),
		Key:       commandbus.Key(conv.Name),
		Payload:   convtask.Payload{Verb: convtask.VerbReopen, Conversation: conv.Name, Actor: in.Actor}.Encode(),
	})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 202, map[string]any{"ok": true, "invocationId": resp.InvocationID, "taskIds": resp.TaskIDs})
}

// handleCommandDelete is POST /command/conversations/{name}/delete, ported
// from handleConversationDelete: an already-absent or deletion-marked
// target is the idempotent success a delete wanted (no task), and anything
// not already Closed is refused 409 immediately — delete never closes as a
// side effect. The cascade over already-closed descendants is the same
// deepest-first walk, with this caller's actor stamped onto every member.
func (s *Server) handleCommandDelete(w http.ResponseWriter, r *http.Request) {
	in, ok := parseCommandBody(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	pre, _, err := s.Conversations.Get(r.Context(), state.Key(name))
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if errors.Is(err, state.ErrNotFound) || !pre.Live() {
		writeJSON(w, 202, map[string]any{"ok": true, "invocationId": "", "taskIds": []string{}})
		return
	}
	if staleConversationID(w, name, pre.ID, in.ConversationID) {
		return
	}
	if pre.Phase != state.PhaseClosed {
		writeJSON(w, 409, map[string]string{"error": fmt.Sprintf(
			"conversation %q is %s, not Closed — close it first. Deleting removes its recorded results, "+
				"which are the only durable copy of what the agent answered", pre.Name, phaseOrOpen(&pre))})
		return
	}
	reqs, err := s.deleteCascadeRequestsForActor(r.Context(), pre.Name, in.Actor)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	resp, err := s.acceptAndEnqueue(r.Context(), reqs...)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 202, map[string]any{"ok": true, "invocationId": resp.InvocationID, "taskIds": resp.TaskIDs})
}

// handleCommandResetContext is POST
// /command/conversations/{name}/reset-context, ported from
// handleContextReset: the clear, the condition and the thread announcement
// are unchanged, run later inside taskResetContext.
func (s *Server) handleCommandResetContext(w http.ResponseWriter, r *http.Request) {
	in, ok := parseCommandBody(w, r)
	if !ok {
		return
	}
	conv, ok := s.commandConversation(w, r, r.PathValue("name"), in.ConversationID)
	if !ok {
		return
	}
	resp, err := s.acceptAndEnqueue(r.Context(), commandbus.SubmitRequest{
		Queue:     ConvQueue,
		CommandID: commandbus.CommandID("command-reset-context:" + conv.Name + ":" + conv.ID + ":r" + strconv.Itoa(int(conv.Reopens))),
		Key:       commandbus.Key(conv.Name),
		Payload:   convtask.Payload{Verb: convtask.VerbResetContext, Conversation: conv.Name, Actor: in.Actor}.Encode(),
	})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 202, map[string]any{"ok": true, "invocationId": resp.InvocationID, "taskIds": resp.TaskIDs})
}

// commandReadEntry is one entry of POST /command/conversations/read — the
// same READ-1 to READ-6 semantics channelread.go's readEntry carries,
// addressing a conversation and a channel DIRECTLY (design D-b) rather than
// a threadId the caller would otherwise have to resolve first.
type commandReadEntry struct {
	Conversation string `json:"conversation"`
	Channel      string `json:"channel"`
	// ReadAt is an opaque RFC3339(-Nano) timestamp string — see
	// channelread.go's readEntry.ReadAt for why that distinction matters.
	ReadAt *string `json:"readAt"`
	Reader string  `json:"reader,omitempty"`
	Rewind bool    `json:"rewind,omitempty"`
}

type commandReadOutcome struct {
	Conversation string `json:"conversation"`
	Channel      string `json:"channel"`
	Reader       string `json:"reader,omitempty"`
	Outcome      string `json:"outcome"`
	Reason       string `json:"reason,omitempty"`
}

// commandReadGroupKey is one (conversation, channel) pair a batch's entries
// are grouped by, so entries hitting one thread share a single patch — the
// same grouping channelread.go's handleChannelRead does by conversation
// alone, widened here because one batch may now name several channels.
type commandReadGroupKey struct{ conversation, channel string }

// handleCommandRead is POST /command/conversations/read. Synchronous, 200
// with per-entry outcomes — not a converted verb, exactly as /channel/read
// never was: the result IS the per-entry outcome, so there is nothing left
// to defer.
func (s *Server) handleCommandRead(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var in struct {
		Actor string             `json:"actor"`
		Reads []commandReadEntry `json:"reads"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		writeJSON(w, 400, map[string]string{"error": errInvalidJSON})
		return
	}
	if !validActor(in.Actor) {
		writeJSON(w, 400, map[string]string{"error": errActorInvalid})
		return
	}
	if len(in.Reads) == 0 {
		writeJSON(w, 400, map[string]string{"error": "reads is empty: nothing to mark"})
		return
	}
	if len(in.Reads) > MaxReadBatch {
		writeJSON(w, 400, map[string]string{"error": fmt.Sprintf(
			"%d reads exceeds the bound of %d; report in batches", len(in.Reads), MaxReadBatch)})
		return
	}
	// A reader key is an OPAQUE token the caller derived — never the
	// identity itself, same rule as /channel/read's.
	for _, e := range in.Reads {
		if strings.Contains(e.Reader, "@") {
			writeJSON(w, 400, map[string]string{"error": "reader must be an OPAQUE key derived by the caller, " +
				"never an identity: the manager stores it verbatim and must not learn who read a conversation"})
			return
		}
	}

	ctx := r.Context()
	now := time.Now()

	results := make([]commandReadOutcome, len(in.Reads))
	groups := map[commandReadGroupKey][]*readTarget{}
	var order []commandReadGroupKey
	for i, e := range in.Reads {
		results[i] = commandReadOutcome{Conversation: e.Conversation, Channel: e.Channel, Reader: e.Reader}
		if e.Conversation == "" || e.Channel == "" || e.ReadAt == nil || *e.ReadAt == "" {
			results[i].Outcome = readFailed
			results[i].Reason = "each read needs a conversation, a channel and a readAt"
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, *e.ReadAt)
		if err != nil {
			results[i].Outcome = readFailed
			results[i].Reason = "readAt must be an RFC3339 timestamp"
			continue
		}
		if e.Rewind && e.Reader == "" {
			results[i].Outcome = readFailed
			results[i].Reason = "a rewind must name a reader"
			continue
		}
		if at.After(now) {
			at = now
		}
		key := commandReadGroupKey{e.Conversation, e.Channel}
		if _, seen := groups[key]; !seen {
			order = append(order, key)
		}
		var target *readTarget
		for _, t := range groups[key] {
			if t.reader == e.Reader {
				target = t
				break
			}
		}
		if target == nil {
			target = &readTarget{reader: e.Reader, at: at, rewind: e.Rewind}
			groups[key] = append(groups[key], target)
		} else if at.After(target.at) {
			target.at = at
			target.rewind = target.rewind || e.Rewind
		}
		target.results = append(target.results, i)
	}

	for _, key := range order {
		s.markThreadRead(ctx, key.conversation, key.channel, groups[key], func(i int, outcome, reason string) {
			results[i].Outcome, results[i].Reason = outcome, reason
		})
	}
	marked, skipped, failed := 0, 0, 0
	for _, res := range results {
		switch res.Outcome {
		case readMarked:
			marked++
		case readSkipped:
			skipped++
		default:
			failed++
		}
	}
	s.emitCommandReadActivity(ctx, in.Actor, marked, skipped, failed)
	writeJSON(w, 200, map[string]any{
		"results": results, "marked": marked, "skipped": skipped, "failed": failed,
	})
}

// emitCommandReadActivity records one read batch's attribution (design
// D-c), the activity-emission half this synchronous verb still owes —
// summarised rather than one event per entry, since each entry's own
// outcome is already the response. A no-op when actor is empty, the same
// rule emitCommandActivity itself follows.
func (s *Server) emitCommandReadActivity(ctx context.Context, actor string, marked, skipped, failed int) {
	if actor == "" {
		return
	}
	s.Activity.Emit(activity.Event{
		Kind: activity.KindCommandRead,
		From: activity.Node(activity.NodeManager, activity.NodeManager),
		Data: map[string]string{
			"actor":   actor,
			"marked":  strconv.Itoa(marked),
			"skipped": strconv.Itoa(skipped),
			"failed":  strconv.Itoa(failed),
		},
	})
	log.FromContext(ctx).Info("command applied", "kind", activity.KindCommandRead, "actor", actor,
		"marked", marked, "skipped", skipped, "failed", failed)
}
