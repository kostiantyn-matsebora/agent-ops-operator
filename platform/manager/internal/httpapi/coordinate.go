// The manager's half of the `aops-mcp-server` contract (design D-F):
//
//	POST /coordinate/invoke     {conversation, agent, task}    -> {member, created}
//	POST /coordinate/close      {conversation, target, reason}
//	POST /coordinate/escalate   {conversation, message}
//	POST /coordinate/read       {conversation|channel, target} -> a projection
//
// Every verb carries the CALLER'S OWN declared identity — a conversation name
// or a channel name — proven by a bearer token the manager derives and
// compares by RE-DERIVATION, never stored: `coordinator:<name>:<conversation>`
// for a coordinated conversation's own token, `channel-reader:<channel>` for
// the second reach class. The server that will eventually forward these
// (`platform/mcp-aops/`, a later phase) decides nothing; every bound in the
// table below is enforced HERE, from the token alone.
package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convtask"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// RegisterCoordinateRoutes wires the /coordinate/* surface. A separate
// function, called from Handler(), rather than more lines inline there — this
// surface has its own auth (per-conversation and per-channel tokens) rather
// than the adapter contract's, and keeping it grouped is what makes that
// visible.
func (s *Server) RegisterCoordinateRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /coordinate/invoke", s.handleCoordinateInvoke)
	mux.HandleFunc("POST /coordinate/close", s.handleCoordinateClose)
	mux.HandleFunc("POST /coordinate/escalate", s.handleCoordinateEscalate)
	mux.HandleFunc("POST /coordinate/read", s.handleCoordinateRead)
	mux.HandleFunc("POST /coordinate/agents", s.handleCoordinateAgents)
	mux.HandleFunc("POST /coordinate/tree", s.handleCoordinateTree)
	mux.HandleFunc("POST /coordinate/open-roots", s.handleCoordinateOpenRoots)
}

// bearerToken reads the presented token, exactly as the adapter contract does.
func bearerToken(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

// errWrongToken is returned (never exposed verbatim) when a presented token
// does not re-derive to the identity the caller declared.
var errWrongToken = errors.New("token does not match the declared identity")

// callerConversation resolves and authenticates the CALLING conversation: the
// caller declares its own ID (the runtime's CONVO_ID, which the chart's aops
// MCPConfig forwards as X-Aops-Conversation), and the manager re-derives
// `coordinator:<coordinatorRef>:<name>` from the master key and compares
// constant-time. A name naming no coordinator-rooted conversation, or a token
// that does not match, both fail identically — the caller learns nothing
// about which.
func (s *Server) callerConversation(ctx context.Context, id, token string) (*state.ConversationRecord, error) {
	if s.AdapterToken == "" || id == "" || token == "" {
		return nil, errWrongToken
	}
	conv, _, err := s.conversationByID(ctx, id)
	if err != nil || !conv.Live() {
		// A deletion-marked record is not a live match (design
		// conversation-identity, Decision 5) — a caller naming it fails
		// identically to a caller naming nothing at all.
		return nil, errWrongToken
	}
	if conv.CoordinatorRef == "" {
		return nil, errWrongToken
	}
	want := chat.DeriveCoordinatorToken(s.AdapterToken, conv.CoordinatorRef, conv.Name)
	if subtle.ConstantTimeCompare([]byte(token), []byte(want)) != 1 {
		return nil, errWrongToken
	}
	return &conv, nil
}

// callerActingForCoordinator authenticates a caller for the Coordinator-owner
// reach class (coordinator-owner-reach, design D-A): unlike callerConversation,
// the presented conversation need not carry a coordinatorRef of its own — an
// ordinary member (the self-heal reaper included) resolves which Coordinator
// it acts for by walking causedBy to its uncaused root
// (chat.Router.ResolveActingCoordinator). The token is STILL
// `coordinator:<name>:<conversation>`, re-derived against the RESOLVED name
// rather than a name read directly off the conversation — no new context,
// no new derivation (design D-D).
//
// A caller that resolves to no Coordinator at all (an ordinary
// Pipeline-addressed conversation) cannot be authenticated here: there is no
// name to re-derive a token against, so it fails identically to a wrong
// token — the server has made no decision either way
// (coordinator-owner-reach: "A Pipeline-addressed conversation is refused").
func (s *Server) callerActingForCoordinator(ctx context.Context, id, token string) (*state.ConversationRecord, error) {
	if s.AdapterToken == "" || id == "" || token == "" {
		return nil, errWrongToken
	}
	conv, _, err := s.conversationByID(ctx, id)
	if err != nil || !conv.Live() {
		// Same live-match exclusion as callerConversation above.
		return nil, errWrongToken
	}
	scope, err := s.Router.ResolveActingCoordinator(ctx, &conv)
	if err != nil || scope.Name == "" {
		return nil, errWrongToken
	}
	want := chat.DeriveCoordinatorToken(s.AdapterToken, scope.Name, conv.Name)
	if subtle.ConstantTimeCompare([]byte(token), []byte(want)) != 1 {
		return nil, errWrongToken
	}
	return &conv, nil
}

// callerChannel authenticates a channel-reader token against the channel it
// declares (design D-F's second reach class).
func (s *Server) callerChannel(ctx context.Context, name, token string) (*agentopsv1alpha1.Channel, error) {
	if s.AdapterToken == "" || name == "" || token == "" {
		return nil, errWrongToken
	}
	var ch agentopsv1alpha1.Channel
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: name}, &ch); err != nil {
		return nil, errWrongToken
	}
	want := chat.DeriveChannelReaderToken(s.AdapterToken, ch.Name)
	if subtle.ConstantTimeCompare([]byte(token), []byte(want)) != 1 {
		return nil, errWrongToken
	}
	return &ch, nil
}

func readJSON(r *http.Request, v any) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(body, v)
}

func writeCoordinateError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// statusFor maps a coordination refusal to the HTTP status a caller can act
// on: scope and validation refusals are 4xx, anything else this handler did
// not anticipate is a 500.
func statusFor(err error) int {
	switch {
	case errors.Is(err, errWrongToken):
		return 401
	case errors.Is(err, chat.ErrMaxParallelMembers):
		return 409
	case errors.Is(err, chat.ErrNotCoordinatorRoot),
		errors.Is(err, chat.ErrUnknownAgent),
		errors.Is(err, chat.ErrCoordinatorCycle),
		errors.Is(err, chat.ErrMaxAgents),
		errors.Is(err, chat.ErrOutOfScope),
		errors.Is(err, chat.ErrOutOfSubtree),
		errors.Is(err, chat.ErrCannotCloseHumanRoot),
		errors.Is(err, chat.ErrNoCoordinatorScope),
		errors.Is(err, chat.ErrCallerClosed):
		return 403
	default:
		return 500
	}
}

type invokeReq struct {
	Conversation string `json:"conversation"`
	Agent        string `json:"agent"`
	Task         string `json:"task"`
}

func (s *Server) handleCoordinateInvoke(w http.ResponseWriter, r *http.Request) {
	var in invokeReq
	if err := readJSON(r, &in); err != nil || in.Agent == "" || in.Task == "" {
		writeJSON(w, 400, map[string]string{"error": `need {"conversation","agent","task"}`})
		return
	}
	ctx := r.Context()
	// callerActingForCoordinator, not callerConversation: invoke's bound now
	// resolves the Coordinator the caller ACTS FOR (coordinator-owner-reach's
	// walk), reachable from a plain MEMBER caller — the reaper included —
	// which carries no coordinatorRef of its own. See InvokeMember's doc
	// comment (chat/coordinate.go).
	caller, err := s.callerActingForCoordinator(ctx, in.Conversation, bearerToken(r))
	if err != nil {
		writeCoordinateError(w, statusFor(err), err)
		return
	}
	result, err := s.Router.InvokeMember(ctx, caller, in.Agent, in.Task)
	if err != nil {
		writeCoordinateError(w, statusFor(err), err)
		return
	}
	// Created or attached, the model delegated: both are a move (design D-A).
	s.stampMove(ctx, caller.Name)
	status := "created"
	if !result.Created {
		status = "attached"
	}
	writeJSON(w, 200, map[string]string{"member": result.Member, "status": status})
}

type closeReq struct {
	Conversation string `json:"conversation"`
	Target       string `json:"target"`
	Reason       string `json:"reason"`
}

// handleCoordinateClose is /coordinate/close's ACCEPT step (async-command-
// bus design D-9, task 5.2/5.5): authentication and resolving target
// default to the caller (a cheap read, exactly as before) still run here,
// synchronously — the widened-scope check CloseCoordinated itself performs
// (one-hop membership, the Coordinator-owner sibling-root widening,
// isHumanInitiated) is NOT cheap in that sense and is deferred into the
// task, which re-derives it fresh when it runs.
//
// D-9's own "a coordinator verb keeps the 200 and body it returns today
// and gains the same two fields": the reply stays 200 {"ok":true}, now
// carrying invocationId/taskIds too, never 202 — the one way this verb's
// wire shape differs from reopen/delete/reset-context/channel-inbound.
//
// The cascade (design D-7, task 5.3): UNLIKE every other close-shaped
// entry point, this one submits ONLY the single VerbCloseCoordinated task
// (taskCloseCoordinated, convtasks.go) — never a pre-built member cascade.
// The scope check CloseCoordinated performs gates the whole subtree, not
// just the target, so decomposing it into CascadeMember tasks ahead of
// that check would close live descendants before an unauthorized
// request's own task ever got a chance to fail it. Router.CloseCoordinated
// already performs its own cascade internally once it confirms the
// caller may act — scope check, self-close and run-time re-check, all
// together, exactly as it did before this change.
func (s *Server) handleCoordinateClose(w http.ResponseWriter, r *http.Request) {
	var in closeReq
	if err := readJSON(r, &in); err != nil || in.Reason == "" {
		writeJSON(w, 400, map[string]string{"error": `need {"conversation","target","reason"} — a coordinator's close requires a reason`})
		return
	}
	ctx := r.Context()
	// callerActingForCoordinator, not callerConversation: close's bound is
	// widened to any open sibling root of the caller's own Coordinator
	// (coordinator-owner-reach), reachable from a plain MEMBER caller — the
	// reaper included — which carries no coordinatorRef of its own.
	caller, err := s.callerActingForCoordinator(ctx, in.Conversation, bearerToken(r))
	if err != nil {
		writeCoordinateError(w, statusFor(err), err)
		return
	}
	target := in.Target
	if target == "" {
		target = caller.Name
	}
	// NO pre-built member cascade here, unlike every other close-shaped
	// entry point in closecascade.go: CloseCoordinated's widened-scope
	// check (membership, sibling-root widening, isHumanInitiated) is
	// deferred into taskCloseCoordinated and gates the WHOLE cascade, not
	// just the target itself — enqueueing CascadeMember tasks ahead of that
	// check would close the target's live descendants before an
	// unauthorized request's own task ever got a chance to fail. Router.
	// CloseCoordinated already performs its own cascade internally
	// (closeWithCascade) once it confirms the caller may act, exactly as it
	// did before this change — one task, not a decomposed one, is correct
	// here.
	rootReq := commandbus.SubmitRequest{
		Queue:     ConvQueue,
		CommandID: commandbus.CommandID("coordinate-close:" + target),
		Key:       commandbus.Key(target),
		Payload: convtask.Payload{
			Verb: convtask.VerbCloseCoordinated, Conversation: target,
			Caller: caller.Name, Reason: in.Reason,
		}.Encode(),
	}
	resp, err := s.acceptAndEnqueue(ctx, rootReq)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	// Stamped at ACCEPT, unconditionally on a successful Submit — not
	// deferred into the task — exactly as /coordinate/invoke's own stamp
	// already runs on an accepted call, "accepted-then-failed... still
	// counts as a move" (design D-A): the verb was accepted, whatever the
	// eventual task outcome.
	s.stampMove(ctx, caller.Name)
	writeJSON(w, 200, map[string]any{"ok": true, "invocationId": resp.InvocationID, "taskIds": resp.TaskIDs})
}

type escalateReq struct {
	Conversation string `json:"conversation"`
	Message      string `json:"message"`
}

// handleCoordinateEscalate is /coordinate/escalate's own ACCEPT step
// (async-command-bus design D-9, task 5.2/5.5): authentication stays here,
// synchronously; the escalate itself (a cascade-close-then-append for a
// CAUSED caller, a plain status patch for an uncaused root) runs later, in
// taskEscalate. The reply stays 200 {"ok":true}, now with
// invocationId/taskIds — D-9's "a coordinator verb keeps the 200... and
// gains the same two fields".
func (s *Server) handleCoordinateEscalate(w http.ResponseWriter, r *http.Request) {
	var in escalateReq
	if err := readJSON(r, &in); err != nil || in.Message == "" {
		writeJSON(w, 400, map[string]string{"error": `need {"conversation","message"}`})
		return
	}
	ctx := r.Context()
	// escalate takes NO conversation argument beyond the caller's own identity
	// (aops-mcp-server): it always acts on the calling conversation, never a
	// member reached through it.
	caller, err := s.callerConversation(ctx, in.Conversation, bearerToken(r))
	if err != nil {
		writeCoordinateError(w, statusFor(err), err)
		return
	}
	resp, err := s.acceptAndEnqueue(ctx, commandbus.SubmitRequest{
		Queue:     ConvQueue,
		CommandID: commandbus.CommandID("escalate:" + caller.Name),
		Key:       commandbus.Key(caller.Name),
		Payload:   convtask.Payload{Verb: convtask.VerbEscalate, Conversation: caller.Name, Reason: in.Message}.Encode(),
	})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	// An escalate on an already-escalated root replays no digest but is
	// still a decision, so it is still a move (design D-A) — stamped at
	// ACCEPT, same reasoning as handleCoordinateClose's own stamp.
	s.stampMove(ctx, caller.Name)
	writeJSON(w, 200, map[string]any{"ok": true, "invocationId": resp.InvocationID, "taskIds": resp.TaskIDs})
}

// stampMove records on the CALLER's inflight run that the verb just accepted
// was a move — `status.inflight.moved` (design D-A, aops-mcp-server: "An
// accepted move is recorded on the caller's inflight run"). Called only after
// InvokeMember, CloseCoordinated or Escalate returned nil: a refused verb
// reached nothing, so it records nothing. A caller with no inflight run (a
// verb from a pod with no unit) stamps nothing, since nothing was dispatched
// and nothing will be judged.
//
// Its own optimistic-locked patch, re-read and retried on conflict, because a
// `/work/done` racing the last verb would otherwise clear the entry under an
// unconditioned merge and lose the mark — a lost mark reads as a false miss,
// the one failure design D-A exists to rule out. The verb itself already
// happened, so a stamp that still fails is logged and never fails the verb.
func (s *Server) stampMove(ctx context.Context, callerName string) {
	if err := s.tryStampMove(ctx, callerName); err != nil {
		log.FromContext(ctx).Info("recording a move on the caller's inflight run",
			"conversation", callerName, "error", err.Error())
	}
}

func (s *Server) tryStampMove(ctx context.Context, callerName string) error {
	_, err := state.Mutate(ctx, s.Conversations, state.Key(callerName), func(c *state.ConversationRecord) error {
		if c.Inflight != nil {
			c.Inflight.Moved = true
		}
		return nil
	})
	return state.IgnoreNotFound(err)
}

// conversationProjection is the bounded view both reach classes get: never a
// transcript, never a run, never the input queue.
type conversationProjection struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Brief       string `json:"brief,omitempty"`
	Phase       string `json:"phase,omitempty"`
	Pipeline    string `json:"pipeline,omitempty"`
	CloseReason string `json:"closeReason,omitempty"`
}

func projectConversation(c *state.ConversationRecord) conversationProjection {
	p := conversationProjection{
		Name: c.Name, Title: c.Title, Brief: c.Brief,
		Phase: c.Phase, CloseReason: c.CloseReason,
	}
	if c.CoordinatorRef != "" {
		p.Pipeline = c.CoordinatorRef
	} else if c.PipelineRef != "" {
		p.Pipeline = c.PipelineRef
	}
	return p
}

type readReq struct {
	Conversation string `json:"conversation,omitempty"`
	Channel      string `json:"channel,omitempty"`
	Target       string `json:"target,omitempty"`
}

// handleCoordinateRead serves BOTH reach classes (design D-F): a coordinated
// conversation reading ONE conversation within its own subtree, at any depth,
// and a channel-reader listing the projection of every conversation with a
// thread on its channel.
func (s *Server) handleCoordinateRead(w http.ResponseWriter, r *http.Request) {
	var in readReq
	if err := readJSON(r, &in); err != nil {
		writeJSON(w, 400, map[string]string{"error": `need {"conversation","target"} or {"channel"}`})
		return
	}
	ctx := r.Context()
	token := bearerToken(r)
	if in.Channel != "" {
		ch, err := s.callerChannel(ctx, in.Channel, token)
		if err != nil {
			writeCoordinateError(w, statusFor(err), err)
			return
		}
		s.readChannelProjection(w, r, ch)
		return
	}
	caller, err := s.callerConversation(ctx, in.Conversation, token)
	if err != nil {
		writeCoordinateError(w, statusFor(err), err)
		return
	}
	target := in.Target
	if target == "" {
		target = caller.Name
	}
	if target == caller.Name {
		writeJSON(w, 200, projectConversation(caller))
		return
	}
	t, _, err := s.Conversations.Get(ctx, state.Key(target))
	if err != nil || !t.Live() {
		// A deletion-marked target is not a live match (design
		// conversation-identity, Decision 5) — read of it answers exactly as
		// a name naming nothing would.
		writeCoordinateError(w, 404, chat.ErrOutOfSubtree)
		return
	}
	inScope, err := s.descendsFrom(ctx, &t, caller.ID)
	if err != nil {
		writeCoordinateError(w, 500, err)
		return
	}
	if !inScope {
		writeCoordinateError(w, 403, chat.ErrOutOfSubtree)
		return
	}
	writeJSON(w, 200, projectConversation(&t))
}

// descendsFrom walks UP from a target conversation's `causedBy` chain,
// reporting whether it reaches ancestorID — the "own subtree, at any depth"
// bound aops-mcp-server states for `read`.
//
// CausedBy.Parent holds the parent's ID, not its Name (conversation-identity
// Decision 6), so the chain is walked and compared on ID throughout — a
// name resolves to an ID only ONCE, by the caller, before the walk starts.
func (s *Server) descendsFrom(ctx context.Context, target *state.ConversationRecord, ancestorID string) (bool, error) {
	cur := target
	for i := 0; i < 1000; i++ {
		if cur.CausedBy == nil {
			return false, nil
		}
		if cur.CausedBy.Parent == ancestorID {
			return true, nil
		}
		parents, err := s.Conversations.List(ctx, state.ByID, cur.CausedBy.Parent)
		if err != nil {
			return false, err
		}
		if len(parents) == 0 {
			return false, nil
		}
		cur = &parents[0]
	}
	return false, errors.New("causedBy chain did not terminate")
}

type agentsReq struct {
	Conversation string `json:"conversation"`
}

// agentEntryView is `list_agents`' whole answer (aops-mcp-server: "name and
// description, and nothing else") — never the target `capabilityRef` or
// `coordinatorRef`, which would leak what a Coordinator wires beyond what its
// own coordinating agent is told to decide between.
type agentEntryView struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (s *Server) handleCoordinateAgents(w http.ResponseWriter, r *http.Request) {
	var in agentsReq
	if err := readJSON(r, &in); err != nil {
		writeJSON(w, 400, map[string]string{"error": `need {"conversation"}`})
		return
	}
	ctx := r.Context()
	caller, err := s.callerConversation(ctx, in.Conversation, bearerToken(r))
	if err != nil {
		writeCoordinateError(w, statusFor(err), err)
		return
	}
	entries, err := s.Router.CoordinatorAgents(ctx, caller)
	if err != nil {
		writeCoordinateError(w, statusFor(err), err)
		return
	}
	out := make([]agentEntryView, 0, len(entries))
	for _, e := range entries {
		out = append(out, agentEntryView{Name: e.Name, Description: e.Description})
	}
	writeJSON(w, 200, map[string]any{"agents": out})
}

// treeNode is `get_tree`'s answer: the same bounded projection `read` gives
// one conversation, plus its own direct members, recursively — never a run,
// an input or a transcript.
type treeNode struct {
	conversationProjection
	Members []*treeNode `json:"members,omitempty"`
}

// buildTree nests a flat descendant list under root by CausedBy.Parent. The
// flat list is walked once into a parent->children index rather than
// searched per node, so the cost is linear in the subtree's size.
func buildTree(root *state.ConversationRecord, descendants []state.ConversationRecord) *treeNode {
	byParent := map[string][]*state.ConversationRecord{}
	for i := range descendants {
		d := &descendants[i]
		byParent[d.CausedBy.Parent] = append(byParent[d.CausedBy.Parent], d)
	}
	var build func(c *state.ConversationRecord) *treeNode
	build = func(c *state.ConversationRecord) *treeNode {
		n := &treeNode{conversationProjection: projectConversation(c)}
		for _, child := range byParent[c.ID] {
			n.Members = append(n.Members, build(child))
		}
		return n
	}
	return build(root)
}

type treeReq struct {
	Conversation string `json:"conversation"`
	Target       string `json:"target,omitempty"`
}

// handleCoordinateTree serves `get_tree`: the caller's own subtree, at any
// depth, rooted at `target` (default: the caller itself). `target` must be
// the caller or one of its own descendants — never an ancestor or a sibling
// branch, the same bound handleCoordinateRead enforces for a single read.
func (s *Server) handleCoordinateTree(w http.ResponseWriter, r *http.Request) {
	var in treeReq
	if err := readJSON(r, &in); err != nil {
		writeJSON(w, 400, map[string]string{"error": `need {"conversation","target"}`})
		return
	}
	ctx := r.Context()
	caller, err := s.callerConversation(ctx, in.Conversation, bearerToken(r))
	if err != nil {
		writeCoordinateError(w, statusFor(err), err)
		return
	}
	target := caller
	if in.Target != "" && in.Target != caller.Name {
		t, _, err := s.Conversations.Get(ctx, state.Key(in.Target))
		if err != nil {
			writeCoordinateError(w, 404, chat.ErrOutOfSubtree)
			return
		}
		inScope, err := s.descendsFrom(ctx, &t, caller.ID)
		if err != nil {
			writeCoordinateError(w, 500, err)
			return
		}
		if !inScope {
			writeCoordinateError(w, 403, chat.ErrOutOfSubtree)
			return
		}
		target = &t
	}
	descendants, err := s.Router.Descendants(ctx, target.ID)
	if err != nil {
		writeCoordinateError(w, 500, err)
		return
	}
	writeJSON(w, 200, buildTree(target, descendants))
}

type openRootsReq struct {
	Conversation string `json:"conversation"`
}

// openRootView is `list_open_roots`' whole answer per root: the same bounded
// projection shape every other coordination read gives, plus Members — see
// chat.OpenRoot.
type openRootView struct {
	Name    string   `json:"name"`
	Title   string   `json:"title,omitempty"`
	Brief   string   `json:"brief,omitempty"`
	Phase   string   `json:"phase,omitempty"`
	Members []string `json:"members,omitempty"`
}

// handleCoordinateOpenRoots serves `list_open_roots` (coordinator-owner-
// reach): the Coordinator-owner reach class's own verb, reachable by any
// caller that resolves to a Coordinator — a plain member (the reaper) as
// much as a root — never by a caller that resolves to none.
func (s *Server) handleCoordinateOpenRoots(w http.ResponseWriter, r *http.Request) {
	var in openRootsReq
	if err := readJSON(r, &in); err != nil {
		writeJSON(w, 400, map[string]string{"error": `need {"conversation"}`})
		return
	}
	ctx := r.Context()
	caller, err := s.callerActingForCoordinator(ctx, in.Conversation, bearerToken(r))
	if err != nil {
		writeCoordinateError(w, statusFor(err), err)
		return
	}
	roots, err := s.Router.ListOpenRoots(ctx, caller)
	if err != nil {
		writeCoordinateError(w, statusFor(err), err)
		return
	}
	out := make([]openRootView, 0, len(roots))
	for _, root := range roots {
		out = append(out, openRootView{
			Name: root.Name, Title: root.Title, Brief: root.Brief,
			Phase: root.Phase, Members: root.Members,
		})
	}
	writeJSON(w, 200, map[string]any{"roots": out})
}

func (s *Server) readChannelProjection(w http.ResponseWriter, r *http.Request, ch *agentopsv1alpha1.Channel) {
	ctx := r.Context()
	all, err := s.Conversations.List(ctx, state.ByAll, "")
	if err != nil {
		writeCoordinateError(w, 500, err)
		return
	}
	out := []conversationProjection{}
	for i := range all {
		c := &all[i]
		if c.ThreadFor(ch.Name) == nil {
			continue
		}
		out = append(out, projectConversation(c))
	}
	writeJSON(w, 200, map[string]any{"conversations": out})
}
