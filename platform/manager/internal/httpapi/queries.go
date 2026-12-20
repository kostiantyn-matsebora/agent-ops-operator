package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// The read-only queries: each payload names what to read, the handler reads
// the read model and returns the wire shape, the binding encodes it.

type ConversationsListQuery struct{}

type SignalsListQuery struct{}

type ActivityQuery struct {
	Since string
	Limit int
}

type StatusQuery struct{}

func (s *Server) registerListQueries() {
	_ = query.Register(s.Queries, func(q ConversationsListQuery) (conversationsListResponse, error) {
		listed, err := s.Runs.ListWithItems(context.Background(), state.ByAll, "")
		if err != nil {
			return conversationsListResponse{}, err
		}
		out := conversationsListResponse{Items: make([]conversationWire, 0, len(listed))}
		for i := range listed {
			rec := listed[i].Record
			out.Items = append(out.Items, newConversationWire(&rec, listed[i].Revision, listed[i].Items))
			if out.Revision == "" {
				out.Revision = string(listed[i].Revision)
			}
		}
		return out, nil
	})
	_ = query.Register(s.Queries, func(q SignalsListQuery) (signalsListResponse, error) {
		listed, err := s.Signals.List(context.Background(), state.SignalAll, "")
		if err != nil {
			return signalsListResponse{}, err
		}
		out := signalsListResponse{Items: make([]signalWire, 0, len(listed))}
		for i := range listed {
			out.Items = append(out.Items, newSignalWire(&listed[i], ""))
		}
		return out, nil
	})
	_ = query.Register(s.Queries, func(q ActivityQuery) (activityResponse, error) {
		if s.Activity == nil {
			return activityResponse{}, &cqrs.Error{Code: cqrs.CodeUnavailable, Detail: errActivityDisabled}
		}
		events, resync := s.Activity.Since(q.Since, q.Limit)
		if events == nil {
			events = []activity.Event{}
		}
		cursor := s.Activity.Latest()
		if len(events) > 0 {
			cursor = events[len(events)-1].Cursor
		}
		return activityResponse{Events: events, Cursor: cursor, Resync: resync}, nil
	})
	_ = query.Register(s.Queries, func(q StatusQuery) (statusResponse, error) {
		ctx := context.Background()
		convSlots, memberSlots, err := s.runtimeSlots(ctx)
		if err != nil {
			return statusResponse{}, err
		}
		out := statusResponse{
			Version:      s.Version,
			Leader:       s.leaderIdentity(ctx),
			Now:          time.Now().UTC().Format(time.RFC3339Nano),
			RuntimeSlots: convSlots,
			MemberSlots:  memberSlots,
			Queues:       []chat.QueueStat{},
			Cooldowns:    []cooldownStat{},
		}
		if s.Ops != nil {
			out.Queues = s.Ops.Stats()
		}
		if open, since := s.breaker().Open(); open {
			o := &storageOutage{}
			if !since.IsZero() {
				o.Since = since.UTC().Format(time.RFC3339)
				o.ForSeconds = time.Since(since).Seconds()
			}
			out.StorageOutage = o
		}
		for _, st := range s.Cooldowns.Stats() {
			out.Cooldowns = append(out.Cooldowns, cooldownStat{Source: st.Source, Suppressed: st.Suppressed, WindowSecs: st.Window.Seconds()})
		}
		return out, nil
	})
}

func noParams(r *http.Request) error {
	for k := range r.URL.Query() {
		return errUnknownQuery(k)
	}
	return nil
}

func errUnknownQuery(k string) error {
	return fmt.Errorf("unknown query parameter %q", k)
}

func (s *Server) conversationsListBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Query(s.Queries,
		func(r *http.Request) (ConversationsListQuery, error) {
			if err := noParams(r); err != nil {
				return ConversationsListQuery{}, err
			}
			return ConversationsListQuery{}, nil
		},
		func(w http.ResponseWriter, resp cqrs.QueryResponse[conversationsListResponse]) {
			writeJSON(w, 200, resp.Data)
		})
}

func (s *Server) signalsListBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Query(s.Queries,
		func(r *http.Request) (SignalsListQuery, error) {
			if err := noParams(r); err != nil {
				return SignalsListQuery{}, err
			}
			return SignalsListQuery{}, nil
		},
		func(w http.ResponseWriter, resp cqrs.QueryResponse[signalsListResponse]) {
			writeJSON(w, 200, resp.Data)
		})
}

func (s *Server) activityBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Query(s.Queries,
		func(r *http.Request) (ActivityQuery, error) {
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			return ActivityQuery{Since: r.URL.Query().Get("since"), Limit: limit}, nil
		},
		func(w http.ResponseWriter, resp cqrs.QueryResponse[activityResponse]) {
			writeJSON(w, 200, resp.Data)
		})
}

func (s *Server) statusBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Query(s.Queries,
		func(r *http.Request) (StatusQuery, error) { return StatusQuery{}, nil },
		func(w http.ResponseWriter, resp cqrs.QueryResponse[statusResponse]) {
			writeJSON(w, 200, resp.Data)
		})
}