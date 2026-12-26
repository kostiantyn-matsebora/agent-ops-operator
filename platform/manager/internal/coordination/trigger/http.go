package trigger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
)

// The manager's half of the `aops-mcp-server` contract:
//
//	POST /coordinate/invoke      {conversation, agent, task}    -> {member, status}
//	POST /coordinate/close       {conversation, target, reason}
//	POST /coordinate/escalate    {conversation, message}
//	POST /coordinate/read        {conversation|channel, target} -> a projection
//	POST /coordinate/agents      {conversation}
//	POST /coordinate/tree        {conversation, target}
//	POST /coordinate/open-roots  {conversation}
//
// Every verb carries the CALLER'S OWN declared identity — a conversation ID or a
// channel name — proven by a bearer token the manager derives and compares by
// RE-DERIVATION, never stored. The route table (still the HTTP edge's, so the
// action-table test sees it) mounts these handlers; the server that forwards to
// them (`platform/mcp-aops/`) decides nothing, and every bound is enforced from
// the token alone.

// HTTP is the /coordinate/* binding over the shared processors.
type HTTP struct {
	Commands *command.Processor
	Queries  *query.Processor
}

// maxBodyBytes bounds a /coordinate/* request body.
const maxBodyBytes = 1 << 20

const (
	fieldError = "error"
	fieldOK    = "ok"
)

const (
	errNeedInvoke     = `need {"conversation","agent","task"}`
	errNeedClose      = `need {"conversation","target","reason"} — a coordinator's close requires a reason`
	errNeedEscalate   = `need {"conversation","message"}`
	errNeedCaller     = `need {"conversation"}`
	errNeedCallerPath = `need {"conversation","target"}`
	errNeedReadShape  = `need {"conversation","target"} or {"channel"}`
)

type invokeReq struct {
	Conversation string `json:"conversation"`
	Agent        string `json:"agent"`
	Task         string `json:"task"`
}

type closeReq struct {
	Conversation string `json:"conversation"`
	Target       string `json:"target"`
	Reason       string `json:"reason"`
}

type escalateReq struct {
	Conversation string `json:"conversation"`
	Message      string `json:"message"`
}

type readReq struct {
	Conversation string `json:"conversation,omitempty"`
	Channel      string `json:"channel,omitempty"`
	Target       string `json:"target,omitempty"`
}

// callerReq is the conversation-naming body every coordinate read shares; Target
// is read only by the tree, ignored by the rest.
type callerReq struct {
	Conversation string `json:"conversation"`
	Target       string `json:"target,omitempty"`
}

// Invoke serves POST /coordinate/invoke. The bound is the Coordinator the caller
// ACTS FOR, reachable from a plain MEMBER caller — the reaper included — which
// carries no coordinatorRef of its own.
func (h *HTTP) Invoke(w http.ResponseWriter, r *http.Request) {
	var in invokeReq
	if err := readJSON(r, &in); err != nil || in.Agent == "" || in.Task == "" {
		httptransport.WriteJSON(w, http.StatusBadRequest, map[string]string{fieldError: errNeedInvoke})
		return
	}
	ctx := r.Context()
	caller, err := h.authenticate(ctx, in.Conversation, bearerToken(r), contract.ReachActing)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	result, err := command.SendWithContext[contract.InvokeMember, contract.MemberInvoked](h.Commands, ctx,
		contract.InvokeMember{Caller: caller.Name, Agent: in.Agent, Task: in.Task})
	if err != nil {
		writeRefusal(w, err)
		return
	}
	// Created or attached, the model delegated: both are a move.
	h.stampMove(ctx, caller.Name)
	status := "created"
	if !result.Created {
		status = "attached"
	}
	httptransport.WriteJSON(w, http.StatusOK, map[string]string{"member": result.Member, "status": status})
}

// Close serves POST /coordinate/close: the ACCEPT step. Authentication and the
// target defaulting to the caller (a cheap read) run here, synchronously; the
// scope check is NOT cheap in that sense and is deferred into the one task this
// posts, which re-derives it fresh when it runs.
//
// This posts ONLY the single CloseCoordinated task, never a pre-built member
// cascade: the scope check gates the whole subtree, not just the target, so
// decomposing it into member closes ahead of that check would close live
// descendants before an unauthorized request's own task ever got a chance to
// refuse it. The handler performs its own cascade once it confirms the caller
// may act.
//
// The verb keeps the 200 and body it always returned and gains invocationId and
// taskIds — never 202, the one way this verb's wire shape differs from the
// others' accepted answers.
func (h *HTTP) Close(w http.ResponseWriter, r *http.Request) {
	var in closeReq
	if err := readJSON(r, &in); err != nil || in.Reason == "" {
		httptransport.WriteJSON(w, http.StatusBadRequest, map[string]string{fieldError: errNeedClose})
		return
	}
	ctx := r.Context()
	// Close's bound is widened to any open sibling root of the caller's own
	// Coordinator, reachable from a plain MEMBER caller.
	caller, err := h.authenticate(ctx, in.Conversation, bearerToken(r), contract.ReachActing)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	target := in.Target
	if target == "" {
		target = caller.Name
	}
	exec, err := command.PostWithContext(h.Commands, ctx, contract.CloseCoordinated{
		Conversation: target, Caller: caller.Name, Reason: in.Reason,
	})
	if err != nil {
		httptransport.WriteJSON(w, http.StatusInternalServerError, map[string]string{fieldError: err.Error()})
		return
	}
	// Stamped at ACCEPT, unconditionally on a successful post — not deferred into
	// the task: the verb was accepted, whatever the eventual task outcome, and an
	// accepted-then-failed verb still counts as a move.
	h.stampMove(ctx, caller.Name)
	writeAccepted(w, exec)
}

// Escalate serves POST /coordinate/escalate: the ACCEPT step. Authentication
// stays here, synchronously; the escalate itself (a cascade-close-then-append for
// a CAUSED caller, a plain status patch for an uncaused root) runs later, in the
// task. escalate takes NO conversation argument beyond the caller's own identity:
// it always acts on the calling conversation, never a member reached through it.
func (h *HTTP) Escalate(w http.ResponseWriter, r *http.Request) {
	var in escalateReq
	if err := readJSON(r, &in); err != nil || in.Message == "" {
		httptransport.WriteJSON(w, http.StatusBadRequest, map[string]string{fieldError: errNeedEscalate})
		return
	}
	ctx := r.Context()
	caller, err := h.authenticate(ctx, in.Conversation, bearerToken(r), contract.ReachConversation)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	exec, err := command.PostWithContext(h.Commands, ctx, contract.Escalate{Conversation: caller.Name, Reason: in.Message})
	if err != nil {
		httptransport.WriteJSON(w, http.StatusInternalServerError, map[string]string{fieldError: err.Error()})
		return
	}
	// An escalate on an already-escalated root replays no digest but is still a
	// decision, so it is still a move — stamped at ACCEPT, same reasoning as Close.
	h.stampMove(ctx, caller.Name)
	writeAccepted(w, exec)
}

// Read serves POST /coordinate/read, BOTH reach classes: a coordinated
// conversation reading ONE conversation within its own subtree, at any depth, and
// a channel-reader listing the projection of every conversation with a thread on
// its channel.
func (h *HTTP) Read() http.HandlerFunc {
	return httptransport.Query(h.Queries, h.decodeRead, encodeRead)
}

// Agents serves POST /coordinate/agents: `list_agents`.
func (h *HTTP) Agents() http.HandlerFunc {
	return httptransport.Query(h.Queries,
		callerDecoder(h, contract.ReachConversation, errNeedCaller, func(caller string, _ callerReq) contract.ListAgents {
			return contract.ListAgents{Caller: caller}
		}), httptransport.EncodeJSON[contract.Agents])
}

// Tree serves POST /coordinate/tree: `get_tree`, the caller's own subtree rooted
// at `target` (default: the caller itself). `target` must be the caller or one of
// its own descendants — never an ancestor or a sibling branch.
func (h *HTTP) Tree() http.HandlerFunc {
	return httptransport.Query(h.Queries,
		callerDecoder(h, contract.ReachConversation, errNeedCallerPath, func(caller string, in callerReq) contract.ReadTree {
			return contract.ReadTree{Caller: caller, Target: in.Target}
		}), httptransport.EncodeJSON[*contract.TreeNode])
}

// OpenRoots serves POST /coordinate/open-roots: `list_open_roots`, the
// Coordinator-owner reach class's own verb, reachable by any caller that resolves
// to a Coordinator — a plain member (the reaper) as much as a root — never by a
// caller that resolves to none.
func (h *HTTP) OpenRoots() http.HandlerFunc {
	return httptransport.Query(h.Queries,
		callerDecoder(h, contract.ReachActing, errNeedCaller, func(caller string, _ callerReq) contract.ListOpenRoots {
			return contract.ListOpenRoots{Caller: caller}
		}), httptransport.EncodeJSON[contract.OpenRoots])
}

// callerDecoder is the one decode every conversation-reach coordinate read
// shares: parse the body, authenticate the caller, let the query build itself. A
// route supplies only its reach, its refusal message and its query constructor.
func callerDecoder[Q any](h *HTTP, reach, need string, build func(caller string, in callerReq) Q) func(*http.Request) (Q, error) {
	return func(r *http.Request) (Q, error) {
		var q Q
		in, err := httptransport.DecodeJSON[callerReq](r)
		if err != nil {
			return q, errors.New(need)
		}
		caller, err := h.authenticate(r.Context(), in.Conversation, bearerToken(r), reach)
		if err != nil {
			return q, err
		}
		return build(caller.Name, in), nil
	}
}

func (h *HTTP) decodeRead(r *http.Request) (contract.ReadQuery, error) {
	in, err := httptransport.DecodeJSON[readReq](r)
	if err != nil {
		return contract.ReadQuery{}, errors.New(errNeedReadShape)
	}
	if in.Channel != "" {
		reader, authErr := h.authenticateChannel(r.Context(), in.Channel, bearerToken(r))
		if authErr != nil {
			return contract.ReadQuery{}, authErr
		}
		return contract.ReadQuery{Channel: reader.Name}, nil
	}
	caller, err := h.authenticate(r.Context(), in.Conversation, bearerToken(r), contract.ReachConversation)
	if err != nil {
		return contract.ReadQuery{}, err
	}
	return contract.ReadQuery{Caller: caller.Name, Target: in.Target}, nil
}

// encodeRead renders the read answer in its two wire shapes: a channel reach
// lists projections under "conversations", a conversation reach is one
// projection.
func encodeRead(w http.ResponseWriter, resp cqrs.QueryResponse[contract.Read]) {
	if resp.Data.Conversations != nil {
		httptransport.WriteJSON(w, http.StatusOK, map[string]any{"conversations": resp.Data.Conversations})
		return
	}
	httptransport.WriteJSON(w, http.StatusOK, resp.Data.Conversation)
}

func (h *HTTP) authenticate(ctx context.Context, conversationID, token, reach string) (contract.Caller, error) {
	resp, err := query.ExecuteWithContext[contract.AuthenticateCaller, contract.Caller](h.Queries, ctx,
		contract.AuthenticateCaller{ConversationID: conversationID, Token: token, Reach: reach})
	return resp.Data, err
}

func (h *HTTP) authenticateChannel(ctx context.Context, channel, token string) (contract.ChannelReader, error) {
	resp, err := query.ExecuteWithContext[contract.AuthenticateChannelReader, contract.ChannelReader](h.Queries, ctx,
		contract.AuthenticateChannelReader{Channel: channel, Token: token})
	return resp.Data, err
}

// stampMove records a move on the caller's inflight run. The verb itself
// already happened, so a stamp that fails is logged and never fails the verb.
func (h *HTTP) stampMove(ctx context.Context, caller string) {
	if _, err := command.SendWithContext[contract.StampMove, contract.MoveStamped](h.Commands, ctx,
		contract.StampMove{Conversation: caller}); err != nil {
		log.FromContext(ctx).Info("recording a move on the caller's inflight run",
			"conversation", caller, "error", err.Error())
	}
}

// writeAccepted answers an accepted verb: 200 with {ok, invocationId, taskIds}.
func writeAccepted(w http.ResponseWriter, exec command.Execution) {
	httptransport.WriteJSON(w, http.StatusOK, map[string]any{
		fieldOK: true, "invocationId": exec.InvocationID, "taskIds": []string{exec.ID},
	})
}

// writeRefusal maps a refusal to the status a caller can act on and writes the
// {"error": detail} body. A coded refusal carries its own status, derived from
// the module's one classification; anything else is internal.
func writeRefusal(w http.ResponseWriter, err error) {
	var coded *cqrs.Error
	if errors.As(err, &coded) {
		httptransport.WriteJSON(w, httptransport.StatusFor(coded.Code), map[string]string{fieldError: coded.Detail})
		return
	}
	httptransport.WriteJSON(w, http.StatusInternalServerError, map[string]string{fieldError: err.Error()})
}

// bearerToken reads the presented token, exactly as the adapter contract does.
func bearerToken(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

func readJSON(r *http.Request, v any) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	if err != nil {
		return fmt.Errorf("read the request body: %w", err)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("decode the request body: %w", err)
	}
	return nil
}
