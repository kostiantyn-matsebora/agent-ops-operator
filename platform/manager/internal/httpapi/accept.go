// The accept step (async-command-bus design D-9): every handler below does
// the CHEAP part inline — auth (already run by the surrounding
// adapter/state auth middleware), shape, an unknown channel/source/
// conversation, a refusal a plain read already settles — then mints one
// invocationId, durably enqueues on the command bus and replies. The work
// itself runs later, on whichever replica's consumer.Pool (cmd/manager)
// next claims the task; the conversation processor's Dispatch (conversationtasks.go)
// is that pool's Handler.
//
// Every verb is a typed command (internal/conversationtask) Posted through the
// processor bound to its lane; its Key is the Route registered beside the type
// and its dedup id the command's own IdempotencyKey.
//
// Queue and Key, by command (this package's own reading of design D-5,
// which names "conv" and "in.signal" but leaves the exact command->queue->
// key table to whoever wires the manager's own verbs onto it):
//
//	Command                                   Queue  Key
//	reopen, delete, reset-context (/command/*)  conv   the conversation
//	the idle timer's auto-close                 conv   the conversation (root)
//	a budget-exceeded close+escalate             conv   the conversation (root)
//	                                                    (always a Coordinator
//	                                                    root by construction)
//	/coordinate/close                           conv   the TARGET (root)
//	/coordinate/escalate                        conv   the conversation
//	/signal/inbound, one admitted signal   in.signal   source + initiationId
//	  (async-signal-ingest)
//	/close, /exit, or a plain reply, on an      in.signal  source + initiationId
//	  addressed reply signal (channel-output-
//	  only design D-i) — handleReplySignal,
//	  the SAME "in.signal" branch any other
//	  admitted signal runs on
//
// A conversation is its own cascade's root for every close-shaped verb
// this package or internal/controller enqueues (design D-7, task 5.3):
// the idle timer's auto-close and a budget-exceeded close+escalate each
// walk their own target's causedBy subtree (closeCascadeRequests,
// closecascade.go) and submit one CascadeMember task per LIVE descendant,
// members before the parent, ahead of that verb's OWN final request — the
// exact Router call that already recursed live over causedBy before this
// change (chat.Router.CloseConversation/AutoCloseConversation/
// CloseBudgetExceeded, unchanged), now reused as the ancestor's own
// run-time re-check.
//
// /coordinate/close does NOT pre-build a member cascade this way — its
// scope check is deferred into the one task it submits and gates the
// whole subtree, so Router.CloseCoordinated performs its own cascade
// internally, only once it has confirmed the caller may act. See
// handleCoordinateClose's and closecascade.go's own doc comments.
//
// A plain chat `/close` (and the console's bulk close, N individual chat
// closes) is the one close-shaped verb this does NOT reach: it is
// discovered only by parsing text inside chat.Router.HandleAddressedReply,
// which already runs INSIDE the "in.signal" consumer's addressed-reply
// branch (handleReplySignal, replysignal.go) with no command processor of its
// own to reach — see closecascade.go's own doc comment for why. It still
// cascades correctly, wholesale, inside that one task.
//
// DELETE is decomposed per D-7's letter too, over an already fully-closed
// subtree with no run-time re-check needed (a Closed conversation can
// invoke no new member): handleCommandDelete (command.go) enqueues one command
// per already-closed descendant, deepest-first, ending with the target
// itself, all sharing the target's name as Key (task 5.10).
//
// in.signal now has both a producer and a consumer (async-signal-ingest):
// handleSignalInbound (publish.go) is the accept step, enqueuing one
// ingest-signal command per admitted signal, and the ingest processor's
// Dispatch (ingesttask.go) is that queue's own consumer.Pool Handler — answering an
// in-place chat command or creating the Signal CR, work that used to run
// inside the request.
package httpapi

import (
	"context"
	"net/http"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler/conversationtask"
)

// ConversationQueue is the one Queue every conversation command travels on —
// see this file's own doc comment for why a conversation is always its own
// key. Re-exported from internal/conversationtask, the package
// internal/controller's own call site (task 5.4) shares it from — one name,
// not two driftable literals.
const ConversationQueue = conversationtask.Queue

// acceptedResponse is ADDED to whatever an endpoint's body already was
// (design D-9's own "added to whatever the endpoint returned before") —
// every accept handler below embeds it rather than replacing the response
// shape outright.
type acceptedResponse struct {
	InvocationID string   `json:"invocationId"`
	TaskIDs      []string `json:"taskIds"`
}

// postCommands is the shared accept adapter: the mechanic (one invocation
// tag, the ordered post, partial-failure reporting) is the library's
// command.PostBatch; this only adapts the executions to the response shape the
// handlers embed. The batch is mixed-type (a cascade's members before its
// parent), so it is []any — each element is routed by its own type. There is
// no per-endpoint accept code.
func (s *Server) postCommands(ctx context.Context, cmds ...any) (acceptedResponse, error) {
	execs, err := command.PostBatchWithContext(s.commandProcessor(), ctx, cmds)
	return acceptedFrom(execs), err
}

// acceptedFrom adapts the library's executions to the response shape every
// accept handler embeds.
func acceptedFrom(execs []command.Execution) acceptedResponse {
	resp := acceptedResponse{TaskIDs: make([]string, 0, len(execs))}
	for _, e := range execs {
		resp.InvocationID = e.InvocationID
		resp.TaskIDs = append(resp.TaskIDs, e.ID)
	}
	return resp
}

// writeAccepted answers an accepted async command: 202 with the recorded
// {ok, invocationId, taskIds} body and a Location link to the first task's
// status (command-query-processor-library task 5.5).
func writeAccepted(w http.ResponseWriter, resp acceptedResponse) {
	if len(resp.TaskIDs) > 0 {
		w.Header().Set("Location", "/state/tasks/"+resp.TaskIDs[0])
	}
	httptransport.WriteJSON(w, 202, map[string]any{fieldOK: true, "invocationId": resp.InvocationID, "taskIds": resp.TaskIDs})
}

// commandProcessor is the shared processor every conversation verb is
// registered on and every accept handler Posts to.
func (s *Server) commandProcessor() *command.Processor {
	s.ensureCommands()
	return s.Commands
}
