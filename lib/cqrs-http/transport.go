package httptransport

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
)

// StatusFor maps a refusal code to an HTTP status (design D14).
func StatusFor(code cqrs.ErrorCode) int {
	switch code {
	case cqrs.CodeNotFound:
		return http.StatusNotFound
	case cqrs.CodeForbidden:
		return http.StatusForbidden
	case cqrs.CodeConflict:
		return http.StatusConflict
	case cqrs.CodeUnavailable:
		return http.StatusServiceUnavailable
	case cqrs.CodeInvalidCommand, cqrs.CodePreconditionFailed:
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

// Binding is one route: its method, path and handler. The handler is built by
// Sync, Async or Query, which supply the mechanics; the binding's decoder and
// encoder supply the wire shape.
type Binding struct {
	Method  string
	Path    string
	Handler http.HandlerFunc
}

// Register mounts bindings on a mux.
func Register(mux *http.ServeMux, bindings ...Binding) {
	for _, b := range bindings {
		mux.HandleFunc(b.Method+" "+b.Path, b.Handler)
	}
}

// WriteJSON writes a JSON body with a status, the manager's convention.
func WriteJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

// writeError maps a refusal to a status and writes the {"error": detail} body.
// A cqrs.Error carries its own code; any other error is an internal refusal.
func writeError(w http.ResponseWriter, err error) {
	if qe, ok := err.(*cqrs.Error); ok {
		WriteJSON(w, StatusFor(qe.Code), map[string]string{"error": qe.Detail})
		return
	}
	if errors.Is(err, command.ErrNotFound) {
		WriteJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if errors.Is(err, command.ErrInvalidRequest) {
		WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
}

func writeDecodeError(w http.ResponseWriter, err error) {
	// A decode step may return a typed refusal (a scoped channel, a disabled
	// feature); honour its code. A plain parse error is a 400.
	if _, ok := err.(*cqrs.Error); ok {
		writeError(w, err)
		return
	}
	WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
}

// Sync builds a handler that decodes a payload, runs Send in the calling
// process, and encodes the typed result. The transport propagates the request
// context; the binding author writes only decode and encode. A refusal maps
// to its status.
func Sync[C, R any](p *command.Processor, decode func(*http.Request) (C, error), encode func(http.ResponseWriter, R)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cmd, err := decode(r)
		if err != nil {
			writeDecodeError(w, err)
			return
		}
		res, err := command.SendWithContext[C, R](p, r.Context(), cmd)
		if err != nil {
			writeError(w, err)
			return
		}
		encode(w, res)
	}
}

// Async builds a handler that decodes a payload, runs Post, and answers 202
// Accepted with a Location link to the execution's status. The encoder writes
// the route's own 202 body; with none, the body is empty.
func Async[C any](p *command.Processor, decode func(*http.Request) (C, error), location func(command.Execution) string, encode func(http.ResponseWriter, command.Execution)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cmd, err := decode(r)
		if err != nil {
			writeDecodeError(w, err)
			return
		}
		exec, err := command.PostWithContext[C](p, r.Context(), cmd)
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Location", location(exec))
		if encode != nil {
			encode(w, exec)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}
}

// Query builds a handler that decodes params, runs Execute, and encodes the
// response. A refusal maps to its status.
func Query[Q, D any](p *query.Processor, decode func(*http.Request) (Q, error), encode func(http.ResponseWriter, cqrs.QueryResponse[D])) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q, err := decode(r)
		if err != nil {
			writeDecodeError(w, err)
			return
		}
		resp, err := query.ExecuteWithContext[Q, D](p, r.Context(), q)
		if err != nil {
			writeError(w, err)
			return
		}
		encode(w, resp)
	}
}