package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// The coordinate reads are pure queries: decode authenticates the caller and
// resolves its identity, the handler reads the bounded projection its reach
// allows, encode writes the wire shape. No handler sees a token or reaches
// into auth — that is decode's job, done once per request.

// CoordinateReadQuery is a resolved read: exactly one reach is set — a
// conversation caller reading its own subtree, or a channel reader listing
// every conversation threaded on its channel.
type CoordinateReadQuery struct {
	Caller  *state.ConversationRecord
	Channel *agentopsv1alpha1.Channel
	Target  string
}

// CoordinateAgentsQuery lists the caller Coordinator's own agent entries.
type CoordinateAgentsQuery struct{ Caller *state.ConversationRecord }

// CoordinateTreeQuery reads the caller's subtree rooted at Target (default:
// the caller itself).
type CoordinateTreeQuery struct {
	Caller *state.ConversationRecord
	Target string
}

// CoordinateOpenRootsQuery lists the open roots of the Coordinator the caller
// acts for.
type CoordinateOpenRootsQuery struct{ Caller *state.ConversationRecord }

// CoordinateReadResult is the read answer in its two wire shapes: a channel
// reach lists projections under "conversations", a conversation reach is one
// projection. MarshalJSON renders whichever reach produced it.
type CoordinateReadResult struct {
	Conversations []conversationProjection
	Conversation  *conversationProjection
}

func (r CoordinateReadResult) MarshalJSON() ([]byte, error) {
	if r.Conversations != nil {
		return json.Marshal(map[string]any{fieldConversations: r.Conversations})
	}
	return json.Marshal(r.Conversation)
}

// CoordinateAgentsResult is list_agents' answer: name and description only.
type CoordinateAgentsResult struct {
	Agents []agentEntryView `json:"agents"`
}

// CoordinateOpenRootsResult is list_open_roots' answer.
type CoordinateOpenRootsResult struct {
	Roots []openRootView `json:"roots"`
}

func (s *Server) registerCoordinateQueries() {
	_ = query.Register(s.Queries, s.readCoordinate)
	_ = query.Register(s.Queries, s.listCoordinateAgents)
	_ = query.Register(s.Queries, s.coordinateTree)
	_ = query.Register(s.Queries, s.listCoordinateOpenRoots)
}

// readCoordinate projects the one conversation a conversation reach names, or
// every conversation a channel reach threads.
func (s *Server) readCoordinate(q CoordinateReadQuery) (CoordinateReadResult, error) {
	if q.Channel != nil {
		return s.channelReadProjection(q.Channel)
	}
	target, err := s.resolveReadTarget(q.Caller, q.Target)
	if err != nil {
		return CoordinateReadResult{}, err
	}
	p := projectConversation(target)
	return CoordinateReadResult{Conversation: &p}, nil
}

// channelReadProjection lists the projection of every conversation with a
// thread on the reader's channel.
func (s *Server) channelReadProjection(ch *agentopsv1alpha1.Channel) (CoordinateReadResult, error) {
	all, err := s.Conversations.List(context.Background(), state.ByAll, "")
	if err != nil {
		return CoordinateReadResult{}, coordError(err)
	}
	out := []conversationProjection{}
	for i := range all {
		c := &all[i]
		if c.ThreadFor(ch.Name) != nil {
			out = append(out, projectConversation(c))
		}
	}
	return CoordinateReadResult{Conversations: out}, nil
}

// resolveReadTarget defaults the target to the caller, then resolves a named
// target within the caller's own subtree.
func (s *Server) resolveReadTarget(caller *state.ConversationRecord, target string) (*state.ConversationRecord, error) {
	if target == "" || target == caller.Name {
		return caller, nil
	}
	t, err := s.conversationNamed(target)
	if err != nil {
		return nil, err
	}
	if !t.Live() {
		return nil, errSubtreeNotFound()
	}
	if err := s.requireInSubtree(t, caller.ID); err != nil {
		return nil, err
	}
	return t, nil
}

// listCoordinateAgents reads the caller Coordinator's agent entries.
func (s *Server) listCoordinateAgents(q CoordinateAgentsQuery) (CoordinateAgentsResult, error) {
	entries, err := s.Router.CoordinatorAgents(context.Background(), q.Caller)
	if err != nil {
		return CoordinateAgentsResult{}, coordError(err)
	}
	out := make([]agentEntryView, 0, len(entries))
	for _, e := range entries {
		out = append(out, agentEntryView{Name: e.Name, Description: e.Description})
	}
	return CoordinateAgentsResult{Agents: out}, nil
}

// coordinateTree reads the caller's subtree rooted at the resolved target.
func (s *Server) coordinateTree(q CoordinateTreeQuery) (*treeNode, error) {
	target, err := s.resolveTreeTarget(q.Caller, q.Target)
	if err != nil {
		return nil, err
	}
	descendants, err := s.Router.Descendants(context.Background(), target.ID)
	if err != nil {
		return nil, coordError(err)
	}
	return buildTree(target, descendants), nil
}

// resolveTreeTarget defaults the target to the caller, then resolves a named
// target within the caller's own subtree. Unlike a read, a tree target is not
// live-checked — a Closed root still has a subtree to draw.
func (s *Server) resolveTreeTarget(caller *state.ConversationRecord, target string) (*state.ConversationRecord, error) {
	if target == "" || target == caller.Name {
		return caller, nil
	}
	t, err := s.conversationNamed(target)
	if err != nil {
		return nil, err
	}
	if err := s.requireInSubtree(t, caller.ID); err != nil {
		return nil, err
	}
	return t, nil
}

// listCoordinateOpenRoots reads the open roots of the caller's Coordinator.
func (s *Server) listCoordinateOpenRoots(q CoordinateOpenRootsQuery) (CoordinateOpenRootsResult, error) {
	roots, err := s.Router.ListOpenRoots(context.Background(), q.Caller)
	if err != nil {
		return CoordinateOpenRootsResult{}, coordError(err)
	}
	out := make([]openRootView, 0, len(roots))
	for _, root := range roots {
		out = append(out, openRootView{
			Name: root.Name, Title: root.Title, Brief: root.Brief,
			Phase: root.Phase, Members: root.Members,
		})
	}
	return CoordinateOpenRootsResult{Roots: out}, nil
}

// conversationNamed resolves a target name to its record, a name naming
// nothing refused as out-of-subtree (the caller learns nothing about which).
func (s *Server) conversationNamed(name string) (*state.ConversationRecord, error) {
	t, _, err := s.Conversations.Get(context.Background(), state.Key(name))
	if err != nil {
		return nil, errSubtreeNotFound()
	}
	return &t, nil
}

// requireInSubtree refuses a target outside the caller's own subtree, at any
// depth. An ancestry that cannot be read fails the read outright.
func (s *Server) requireInSubtree(target *state.ConversationRecord, ancestorID string) error {
	inScope, err := s.descendsFrom(context.Background(), target, ancestorID)
	if err != nil {
		return coordError(err)
	}
	if !inScope {
		return errOutOfSubtree()
	}
	return nil
}

func errSubtreeNotFound() error {
	return &cqrs.Error{Code: cqrs.CodeNotFound, Detail: chat.ErrOutOfSubtree.Error()}
}

func errOutOfSubtree() error {
	return &cqrs.Error{Code: cqrs.CodeForbidden, Detail: chat.ErrOutOfSubtree.Error()}
}

// coordError classifies a domain refusal once, for both the query handlers
// and (via statusFor) the coordinate verbs, so the two surfaces cannot drift.
func coordError(err error) error {
	return &cqrs.Error{Code: coordinateErrorCode(err), Detail: err.Error()}
}

// coordinateErrorCode is the one classification of a coordination refusal.
// statusFor derives the HTTP status from it; the query handlers carry it as a
// cqrs.Error code.
func coordinateErrorCode(err error) cqrs.ErrorCode {
	switch {
	case errors.Is(err, errWrongToken):
		return cqrs.CodeUnauthorized
	case errors.Is(err, chat.ErrMaxParallelMembers):
		return cqrs.CodeConflict
	case errors.Is(err, chat.ErrNotCoordinatorRoot),
		errors.Is(err, chat.ErrUnknownAgent),
		errors.Is(err, chat.ErrCoordinatorCycle),
		errors.Is(err, chat.ErrMaxAgents),
		errors.Is(err, chat.ErrOutOfScope),
		errors.Is(err, chat.ErrOutOfSubtree),
		errors.Is(err, chat.ErrCannotCloseHumanRoot),
		errors.Is(err, chat.ErrNoCoordinatorScope),
		errors.Is(err, chat.ErrCallerClosed):
		return cqrs.CodeForbidden
	default:
		return cqrs.CodeInternal
	}
}

// ---- decode: authenticate the caller, resolve its identity ----------------

var (
	errNeedConversation       = errors.New(`need {"conversation"}`)
	errNeedConversationTarget = errors.New(`need {"conversation","target"}`)
	errNeedReadShape          = errors.New(`need {"conversation","target"} or {"channel"}`)
)

// callerResolver resolves a declared identity to its record from the request
// context, the conversation name and the proven token.
type callerResolver func(context.Context, string, string) (*state.ConversationRecord, error)

// conversationCaller is the one auth step every conversation-reach decode
// shares: prove the token against the declared identity through the given
// resolver, refuse uniformly.
func (s *Server) conversationCaller(r *http.Request, conversation string, resolve callerResolver) (*state.ConversationRecord, error) {
	caller, err := resolve(r.Context(), conversation, bearerToken(r))
	if err != nil {
		return nil, coordError(err)
	}
	return caller, nil
}

func (s *Server) decodeCoordinateRead(r *http.Request) (CoordinateReadQuery, error) {
	in, err := httptransport.DecodeJSON[readReq](r)
	if err != nil {
		return CoordinateReadQuery{}, errNeedReadShape
	}
	if in.Channel != "" {
		ch, err := s.callerChannel(r.Context(), in.Channel, bearerToken(r))
		if err != nil {
			return CoordinateReadQuery{}, coordError(err)
		}
		return CoordinateReadQuery{Channel: ch}, nil
	}
	caller, err := s.conversationCaller(r, in.Conversation, s.callerConversation)
	if err != nil {
		return CoordinateReadQuery{}, err
	}
	return CoordinateReadQuery{Caller: caller, Target: in.Target}, nil
}

// decodeCoordinateQuery is the one decode every conversation-reach coordinate
// read shares: parse the conversation-naming body, authenticate the caller
// through resolve, build the query from the resolved caller. Each route
// supplies only its resolver, its refusal message and its query construction.
func decodeCoordinateQuery[Q any](s *Server, r *http.Request, resolve callerResolver, need error, build func(*state.ConversationRecord, coordinateReq) Q) (Q, error) {
	var zero Q
	in, err := httptransport.DecodeJSON[coordinateReq](r)
	if err != nil {
		return zero, need
	}
	caller, err := s.conversationCaller(r, in.Conversation, resolve)
	if err != nil {
		return zero, err
	}
	return build(caller, in), nil
}

func (s *Server) decodeCoordinateAgents(r *http.Request) (CoordinateAgentsQuery, error) {
	return decodeCoordinateQuery(s, r, s.callerConversation, errNeedConversation,
		func(c *state.ConversationRecord, _ coordinateReq) CoordinateAgentsQuery {
			return CoordinateAgentsQuery{Caller: c}
		})
}

func (s *Server) decodeCoordinateTree(r *http.Request) (CoordinateTreeQuery, error) {
	return decodeCoordinateQuery(s, r, s.callerConversation, errNeedConversationTarget,
		func(c *state.ConversationRecord, in coordinateReq) CoordinateTreeQuery {
			return CoordinateTreeQuery{Caller: c, Target: in.Target}
		})
}

func (s *Server) decodeCoordinateOpenRoots(r *http.Request) (CoordinateOpenRootsQuery, error) {
	return decodeCoordinateQuery(s, r, s.callerActingForCoordinator, errNeedConversation,
		func(c *state.ConversationRecord, _ coordinateReq) CoordinateOpenRootsQuery {
			return CoordinateOpenRootsQuery{Caller: c}
		})
}