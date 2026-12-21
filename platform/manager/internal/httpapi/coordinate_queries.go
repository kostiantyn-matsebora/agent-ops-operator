package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

type CoordinateReadQuery struct{ Conversation, Target, Channel, Token string }

type CoordinateAgentsQuery struct{ Conversation, Token string }

type CoordinateTreeQuery struct{ Conversation, Target, Token string }

type CoordinateOpenRootsQuery struct{ Conversation, Token string }

func (s *Server) registerCoordinateQueries() {
	_ = query.Register(s.Queries, func(q CoordinateReadQuery) (any, error) {
		ctx := context.Background()
		if q.Channel != "" {
			ch, err := s.callerChannel(ctx, q.Channel, q.Token)
			if err != nil {
				return nil, err
			}
			all, err := s.Conversations.List(ctx, state.ByAll, "")
			if err != nil {
				return nil, err
			}
			out := []conversationProjection{}
			for i := range all {
				c := &all[i]
				if c.ThreadFor(ch.Name) == nil {
					continue
				}
				out = append(out, projectConversation(c))
			}
			return map[string]any{fieldConversations: out}, nil
		}
		caller, err := s.callerConversation(ctx, q.Conversation, q.Token)
		if err != nil {
			return nil, err
		}
		target := q.Target
		if target == "" {
			target = caller.Name
		}
		if target == caller.Name {
			return projectConversation(caller), nil
		}
		t, _, err := s.Conversations.Get(ctx, state.Key(target))
		if err != nil || !t.Live() {
			return nil, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: chat.ErrOutOfSubtree.Error()}
		}
		inScope, err := s.descendsFrom(ctx, &t, caller.ID)
		if err != nil {
			return nil, err
		}
		if !inScope {
			return nil, chat.ErrOutOfSubtree
		}
		return projectConversation(&t), nil
	})
	_ = query.Register(s.Queries, func(q CoordinateAgentsQuery) (any, error) {
		ctx := context.Background()
		caller, err := s.callerConversation(ctx, q.Conversation, q.Token)
		if err != nil {
			return nil, err
		}
		entries, err := s.Router.CoordinatorAgents(ctx, caller)
		if err != nil {
			return nil, err
		}
		out := make([]agentEntryView, 0, len(entries))
		for _, e := range entries {
			out = append(out, agentEntryView{Name: e.Name, Description: e.Description})
		}
		return map[string]any{fieldAgents: out}, nil
	})
	_ = query.Register(s.Queries, func(q CoordinateTreeQuery) (any, error) {
		ctx := context.Background()
		caller, err := s.callerConversation(ctx, q.Conversation, q.Token)
		if err != nil {
			return nil, err
		}
		target := caller
		if q.Target != "" && q.Target != caller.Name {
			t, _, err := s.Conversations.Get(ctx, state.Key(q.Target))
			if err != nil {
				return nil, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: chat.ErrOutOfSubtree.Error()}
			}
			inScope, err := s.descendsFrom(ctx, &t, caller.ID)
			if err != nil {
				return nil, err
			}
			if !inScope {
				return nil, chat.ErrOutOfSubtree
			}
			target = &t
		}
		descendants, err := s.Router.Descendants(ctx, target.ID)
		if err != nil {
			return nil, err
		}
		return buildTree(target, descendants), nil
	})
	_ = query.Register(s.Queries, func(q CoordinateOpenRootsQuery) (any, error) {
		ctx := context.Background()
		caller, err := s.callerActingForCoordinator(ctx, q.Conversation, q.Token)
		if err != nil {
			return nil, err
		}
		roots, err := s.Router.ListOpenRoots(ctx, caller)
		if err != nil {
			return nil, err
		}
		out := make([]openRootView, 0, len(roots))
		for _, root := range roots {
			out = append(out, openRootView{
				Name: root.Name, Title: root.Title, Brief: root.Brief,
				Phase: root.Phase, Members: root.Members,
			})
		}
		return map[string]any{fieldRoots: out}, nil
	})
}

// coordinateQueryBinding keeps the coordinate reads' own error convention
// (statusFor + writeCoordinateError) and per-conversation token auth.
func coordinateQueryBinding[Q any](s *Server, decode func(*http.Request) (Q, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q, err := decode(r)
		if err != nil {
			httptransport.WriteJSON(w, 400, map[string]string{fieldError: err.Error()})
			return
		}
		resp, err := query.ExecuteWithContext[Q, any](s.Queries, r.Context(), q)
		if err != nil {
			// A handler-chosen code maps straight to its status; an Internal
			// wrap means the processor normalized a plain domain error, so the
			// coordinate convention (statusFor) reaches the cause.
			if qe, ok := err.(*cqrs.Error); ok && qe.Code != cqrs.CodeInternal {
				writeCoordinateError(w, httptransport.StatusFor(qe.Code), errors.New(qe.Detail))
				return
			}
			writeCoordinateError(w, statusFor(err), err)
			return
		}
		httptransport.WriteJSON(w, 200, resp.Data)
	}
}

func (s *Server) decodeCoordinateRead(r *http.Request) (CoordinateReadQuery, error) {
	var in readReq
	if err := readJSON(r, &in); err != nil {
		return CoordinateReadQuery{}, errors.New(`need {"conversation","target"} or {"channel"}`)
	}
	return CoordinateReadQuery{Conversation: in.Conversation, Target: in.Target, Channel: in.Channel, Token: bearerToken(r)}, nil
}

func (s *Server) decodeCoordinateAgents(r *http.Request) (CoordinateAgentsQuery, error) {
	var in agentsReq
	if err := readJSON(r, &in); err != nil {
		return CoordinateAgentsQuery{}, errors.New(`need {"conversation"}`)
	}
	return CoordinateAgentsQuery{Conversation: in.Conversation, Token: bearerToken(r)}, nil
}

func (s *Server) decodeCoordinateTree(r *http.Request) (CoordinateTreeQuery, error) {
	var in treeReq
	if err := readJSON(r, &in); err != nil {
		return CoordinateTreeQuery{}, errors.New(`need {"conversation","target"}`)
	}
	return CoordinateTreeQuery{Conversation: in.Conversation, Target: in.Target, Token: bearerToken(r)}, nil
}

func (s *Server) decodeCoordinateOpenRoots(r *http.Request) (CoordinateOpenRootsQuery, error) {
	var in openRootsReq
	if err := readJSON(r, &in); err != nil {
		return CoordinateOpenRootsQuery{}, errors.New(`need {"conversation"}`)
	}
	return CoordinateOpenRootsQuery{Conversation: in.Conversation, Token: bearerToken(r)}, nil
}
