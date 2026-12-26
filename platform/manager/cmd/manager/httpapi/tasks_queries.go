package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
)

type TasksListQuery struct{}

type TaskGetQuery struct {
	ID string
}

type DeadLettersQuery struct {
	Queue string
}

type taskStatWire struct {
	Queue            string `json:"queue"`
	Kind             string `json:"kind,omitempty"`
	Pending          int    `json:"pending"`
	Scheduled        int    `json:"scheduled"`
	Running          int    `json:"running"`
	Dead             int    `json:"dead"`
	Parked           int    `json:"parked"`
	OldestPendingAge string `json:"oldestPendingAge,omitempty"`
}

type tasksListResponse struct {
	Stats []taskStatWire `json:"stats"`
}

func (s *Server) busConfigured() error {
	if s.Transport == nil {
		return &cqrs.Error{Code: cqrs.CodeUnavailable, Detail: "command bus not configured"}
	}
	return nil
}

func (s *Server) registerTaskQueries() {
	_ = query.Register(s.Queries, s.listTasks)
	_ = query.Register(s.Queries, s.getTask)
	_ = query.Register(s.Queries, s.listDeadLetters)
}

// listTasks reports every declared queue's counters.
func (s *Server) listTasks(_ TasksListQuery) (tasksListResponse, error) {
	if err := s.busConfigured(); err != nil {
		return tasksListResponse{}, err
	}
	out := tasksListResponse{}
	for _, decl := range command.DefaultInventory() {
		st, err := s.Transport.Stats(context.Background(), decl.Queue, decl.Kind)
		if err != nil {
			return tasksListResponse{}, err
		}
		out.Stats = append(out.Stats, newTaskStatWire(decl, st))
	}
	return out, nil
}

func newTaskStatWire(decl command.Declaration, st command.QueueStats) taskStatWire {
	sw := taskStatWire{
		Queue: string(decl.Queue), Kind: string(decl.Kind), Pending: st.Pending,
		Scheduled: st.Scheduled, Running: st.Running, Dead: st.Dead, Parked: st.Parked,
	}
	if st.OldestPendingAge > 0 {
		sw.OldestPendingAge = st.OldestPendingAge.String()
	}
	return sw
}

// getTask reads one task record by id.
func (s *Server) getTask(q TaskGetQuery) (taskWire, error) {
	if err := s.busConfigured(); err != nil {
		return taskWire{}, err
	}
	task, err := s.Transport.GetTask(context.Background(), q.ID)
	if errors.Is(err, command.ErrNotFound) {
		return taskWire{}, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: err.Error()}
	}
	if err != nil {
		return taskWire{}, err
	}
	return newTaskWire(task), nil
}

// listDeadLetters reads one queue's dead letters.
func (s *Server) listDeadLetters(q DeadLettersQuery) ([]taskWire, error) {
	if err := s.busConfigured(); err != nil {
		return nil, err
	}
	tasks, err := s.Transport.DeadLetters(context.Background(), command.Queue(q.Queue))
	if err != nil {
		return nil, err
	}
	out := make([]taskWire, 0, len(tasks))
	for i := range tasks {
		out = append(out, newTaskWire(tasks[i]))
	}
	return out, nil
}

func (s *Server) decodeTaskGet(r *http.Request) (TaskGetQuery, error) {
	if err := noParams(r); err != nil {
		return TaskGetQuery{}, err
	}
	return TaskGetQuery{ID: r.PathValue(pathID)}, nil
}

func (s *Server) decodeDeadLetters(r *http.Request) (DeadLettersQuery, error) {
	for k := range r.URL.Query() {
		if k != queryQueue {
			return DeadLettersQuery{}, errUnknownQuery(k)
		}
	}
	return DeadLettersQuery{Queue: r.URL.Query().Get(queryQueue)}, nil
}

// encodeDeadLetters wraps the list under "items", the shape /state/dead-letters
// has always served.
func (s *Server) encodeDeadLetters(w http.ResponseWriter, resp cqrs.QueryResponse[[]taskWire]) {
	httptransport.WriteJSON(w, http.StatusOK, map[string]any{fieldItems: resp.Data})
}
