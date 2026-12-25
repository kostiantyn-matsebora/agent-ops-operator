package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

type PipelineResolvedQuery struct{ Name string }

const (
	errIconNotFound = "icon not found"
)

type IconGetQuery struct{ Ref string }

func (s *Server) registerPipelineQueries() {
	_ = query.Register(s.Queries, s.resolvePipeline)
	_ = query.Register(s.Queries, s.getIcon)
}

// resolvePipeline serves one Pipeline's resolved wiring.
func (s *Server) resolvePipeline(q PipelineResolvedQuery) (resolvedResponse, error) {
	return s.processPipelineResolved(context.Background(), q.Name)
}

// getIcon reads one cached icon by reference; a missing store, an empty ref
// and an unknown ref are all not-found.
func (s *Server) getIcon(q IconGetQuery) (state.Icon, error) {
	if q.Ref == "" || s.Icons == nil {
		return state.Icon{}, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: errIconNotFound}
	}
	icon, err := s.Icons.Get(context.Background(), state.Key(q.Ref))
	if errors.Is(err, state.ErrNotFound) {
		return state.Icon{}, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: err.Error()}
	}
	if err != nil {
		return state.Icon{}, err
	}
	return icon, nil
}

// iconGetBinding keeps /state/icons' own wire convention: the raw icon bytes
// with their content type, not a JSON envelope.
func (s *Server) handleStateIconGet(w http.ResponseWriter, r *http.Request) {
	for k := range r.URL.Query() {
		if k != queryRef {
			httptransport.WriteJSON(w, http.StatusBadRequest, map[string]string{fieldError: errUnknownQuery(k).Error()})
			return
		}
	}
	resp, err := query.ExecuteWithContext[IconGetQuery, state.Icon](s.Queries, r.Context(), IconGetQuery{Ref: r.URL.Query().Get(queryRef)})
	if err != nil {
		var qe *cqrs.Error
		if errors.As(err, &qe) {
			httptransport.WriteJSON(w, httptransport.StatusFor(qe.Code), map[string]string{fieldError: qe.Detail})
			return
		}
		httptransport.WriteJSON(w, http.StatusInternalServerError, map[string]string{fieldError: err.Error()})
		return
	}
	w.Header().Set(headerContentType, resp.Data.ContentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(resp.Data.Data)
}

func (s *Server) decodePipelineResolved(r *http.Request) (PipelineResolvedQuery, error) {
	return PipelineResolvedQuery{Name: r.PathValue(pathName)}, nil
}
