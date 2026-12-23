package httptransport

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
)

// StatusFor maps a refusal code to an HTTP status (design D14).
func StatusFor(code cqrs.ErrorCode) int {
	switch code {
	case cqrs.CodeNotFound:
		return http.StatusNotFound
	case cqrs.CodeUnauthorized:
		return http.StatusUnauthorized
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

// EncodeJSON is the generic query encoder: 200 with the response data as JSON.
// A query whose wire shape IS its data needs no encoder of its own — Query
// defaults to this. A result type with two wire shapes renders them in its own
// MarshalJSON, still served by this one encoder.
func EncodeJSON[D any](w http.ResponseWriter, resp cqrs.QueryResponse[D]) {
	WriteJSON(w, http.StatusOK, resp.Data)
}

// DecodeJSON reads and unmarshals a JSON request body into In, the generic
// half of every decode. The route's own decode supplies the auth and the
// query construction; this owns the body mechanic. A read or parse failure is
// returned for the caller to shape into its own refusal.
func DecodeJSON[In any](r *http.Request) (In, error) {
	var in In
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return in, fmt.Errorf("read request body: %w", err)
	}
	if err = json.Unmarshal(body, &in); err != nil {
		return in, fmt.Errorf("decode request body: %w", err)
	}
	return in, nil
}

// writeError maps a refusal to a status and writes the {"error": detail} body.
// A cqrs.Error carries its own code; any other error is an internal refusal.
func writeError(w http.ResponseWriter, err error) {
	var qe *cqrs.Error
	if errors.As(err, &qe) {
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
	var qe *cqrs.Error
	if errors.As(err, &qe) {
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

// Async builds a handler that decodes one command, posts it, and answers 202
// Accepted with a Location link to the execution's status. The encoder writes
// the route's own accepted body and status; with none, the body is an empty 202.
// A command implementing IdempotencyKey() string keeps its deterministic dedup id.
func Async[C any](p *command.Processor, decode func(*http.Request) (C, error), location func(command.Execution) string, encode func(http.ResponseWriter, command.Execution)) http.HandlerFunc {
	return AsyncBatch[C](p,
		func(r *http.Request) ([]C, error) {
			c, err := decode(r)
			if err != nil {
				return nil, err
			}
			return []C{c}, nil
		},
		func(execs []command.Execution) string {
			if len(execs) == 0 {
				return ""
			}
			return location(execs[0])
		},
		func(w http.ResponseWriter, execs []command.Execution) {
			if encode != nil && len(execs) > 0 {
				encode(w, execs[0])
			}
		})
}

// AsyncBatch builds a handler that decodes an ordered batch of commands, posts
// them under ONE invocation tag (members before parent, the cascade order), and
// answers with the route's own accepted body. The encoder owns the status and
// shape — a verb that answers 200 with {ok, invocationId, taskIds} writes exactly
// that. With no encoder the answer is an empty 202. A failure partway returns the
// executions accepted before it alongside the error, which writeError reports.
func AsyncBatch[C any](p *command.Processor, decode func(*http.Request) ([]C, error), location func([]command.Execution) string, encode func(http.ResponseWriter, []command.Execution)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cmds, err := decode(r)
		if err != nil {
			writeDecodeError(w, err)
			return
		}
		execs, err := command.PostBatchWithContext[C](p, r.Context(), cmds)
		if err != nil {
			writeError(w, err)
			return
		}
		if location != nil {
			if loc := location(execs); loc != "" {
				w.Header().Set("Location", loc)
			}
		}
		if encode != nil {
			encode(w, execs)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}
}

// Query builds a handler that decodes params, runs Execute, and encodes the
// response. A refusal maps to its status.
func Query[Q, D any](p *query.Processor, decode func(*http.Request) (Q, error), encode func(http.ResponseWriter, cqrs.QueryResponse[D])) http.HandlerFunc {
	if encode == nil {
		encode = EncodeJSON[D]
	}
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
