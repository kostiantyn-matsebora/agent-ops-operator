package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	signalstore "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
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
	_ = query.Register(s.Queries, s.listConversations)
	_ = query.Register(s.Queries, s.listSignals)
	_ = query.Register(s.Queries, s.readActivity)
	_ = query.Register(s.Queries, s.readStatus)
}

// listConversations projects every conversation with its run items; the list
// revision is the first record's.
func (s *Server) listConversations(_ ConversationsListQuery) (conversationsListResponse, error) {
	listed, err := s.Runs.ListWithItems(context.Background(), state.ByAll, "")
	if err != nil {
		return conversationsListResponse{}, err
	}
	out := conversationsListResponse{Items: make([]conversationWire, 0, len(listed))}
	for i := range listed {
		rec := listed[i].Record
		out.Items = append(out.Items, newConversationWire(&rec, listed[i].Revision, listed[i].Items, s.queuedInputs(context.Background(), rec.Name)))
		if out.Revision == "" {
			out.Revision = string(listed[i].Revision)
		}
	}
	return out, nil
}

// listSignals projects every stored signal.
func (s *Server) listSignals(_ SignalsListQuery) (signalsListResponse, error) {
	listed, err := s.Signals.List(context.Background(), signalstore.SignalAll, "")
	if err != nil {
		return signalsListResponse{}, err
	}
	out := signalsListResponse{Items: make([]signalWire, 0, len(listed))}
	for i := range listed {
		out.Items = append(out.Items, newSignalWire(&listed[i], ""))
	}
	return out, nil
}

// readActivity serves the activity backlog after the caller's cursor.
func (s *Server) readActivity(q ActivityQuery) (activityResponse, error) {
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
}

// readStatus composes the manager's live status: slots, queues, outage and
// cooldowns.
func (s *Server) readStatus(_ StatusQuery) (statusResponse, error) {
	ctx := context.Background()
	convSlots, memberSlots, err := s.runtimeSlots(ctx)
	if err != nil {
		return statusResponse{}, err
	}
	out := statusResponse{
		Version:       s.Version,
		Leader:        s.leaderIdentity(ctx),
		Now:           time.Now().UTC().Format(time.RFC3339Nano),
		RuntimeSlots:  convSlots,
		MemberSlots:   memberSlots,
		Queues:        []channelshandler.QueueStat{},
		Cooldowns:     s.cooldownStats(),
		StorageOutage: s.storageOutageView(),
	}
	if s.Ops != nil {
		out.Queues = s.Ops.Stats()
	}
	return out, nil
}

// storageOutageView reports the open storage breaker, or nil when it is closed.
func (s *Server) storageOutageView() *storageOutage {
	open, since := s.breaker().Open()
	if !open {
		return nil
	}
	o := &storageOutage{}
	if !since.IsZero() {
		o.Since = since.UTC().Format(time.RFC3339)
		o.ForSeconds = time.Since(since).Seconds()
	}
	return o
}

// cooldownStats projects every source's cooldown window.
func (s *Server) cooldownStats() []cooldownStat {
	stats := s.Cooldowns.Stats()
	out := make([]cooldownStat, 0, len(stats))
	for _, st := range stats {
		out = append(out, cooldownStat{Source: st.Source, Suppressed: st.Suppressed, WindowSecs: st.Window.Seconds()})
	}
	return out
}

// decodeNoParams is the decoder of a query that takes no parameters: any
// query parameter is refused.
func decodeNoParams[Q any](r *http.Request) (Q, error) {
	var q Q
	if err := noParams(r); err != nil {
		return q, err
	}
	return q, nil
}

// decodeIgnoringParams is the decoder of a query that tolerates any
// parameters and reads none.
func decodeIgnoringParams[Q any](*http.Request) (Q, error) {
	var q Q
	return q, nil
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

func (s *Server) decodeActivity(r *http.Request) (ActivityQuery, error) {
	limit, _ := strconv.Atoi(r.URL.Query().Get(queryLimit))
	return ActivityQuery{Since: r.URL.Query().Get(querySince), Limit: limit}, nil
}
