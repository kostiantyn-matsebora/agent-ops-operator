package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

type PipelineResolvedQuery struct{ Name string }

type IconGetQuery struct{ Ref string }

func (s *Server) registerPipelineQueries() {
	_ = query.Register(s.Queries, func(q PipelineResolvedQuery) (resolvedResponse, error) {
		return s.processPipelineResolved(context.Background(), q.Name)
	})
	_ = query.Register(s.Queries, func(q IconGetQuery) (state.Icon, error) {
		if q.Ref == "" || s.Icons == nil {
			return state.Icon{}, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: "icon not found"}
		}
		icon, err := s.Icons.Get(context.Background(), state.Key(q.Ref))
		if err != nil {
			if errors.Is(err, state.ErrNotFound) {
				return state.Icon{}, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: err.Error()}
			}
			return state.Icon{}, err
		}
		return icon, nil
	})
}

func (s *Server) pipelineResolvedBinding() http.HandlerFunc {
	s.ensureCommands()
	return httptransport.Query(s.Queries,
		func(r *http.Request) (PipelineResolvedQuery, error) {
			return PipelineResolvedQuery{Name: r.PathValue("name")}, nil
		},
		func(w http.ResponseWriter, resp cqrs.QueryResponse[resolvedResponse]) {
			writeJSON(w, 200, resp.Data)
		})
}

// iconGetBinding keeps /state/icons' own wire convention: the raw icon bytes
// with their content type, not a JSON envelope.
func (s *Server) iconGetBinding() http.HandlerFunc {
	s.ensureCommands()
	return func(w http.ResponseWriter, r *http.Request) {
		for k := range r.URL.Query() {
			if k != "ref" {
				writeJSON(w, 400, map[string]string{"error": errUnknownQuery(k).Error()})
				return
			}
		}
		resp, err := query.ExecuteWithContext[IconGetQuery, state.Icon](s.Queries, r.Context(), IconGetQuery{Ref: r.URL.Query().Get("ref")})
		if err != nil {
			if qe, ok := err.(*cqrs.Error); ok {
				writeJSON(w, httptransport.StatusFor(qe.Code), map[string]string{"error": qe.Detail})
				return
			}
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", resp.Data.ContentType)
		w.WriteHeader(200)
		_, _ = w.Write(resp.Data.Data)
	}
}