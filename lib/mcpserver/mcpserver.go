// Package mcpserver is the MCP protocol surface the first-party MCP servers
// share: JSON-RPC 2.0 over a single streamable-HTTP endpoint. Every tool call
// completes within its own request, so the server keeps no session state
// between them — the "streamable" half of the transport is unused on purpose:
// a single JSON response is exactly what the spec allows a server to answer
// with when it has nothing further to stream.
//
// The package owns the mechanics — framing, the method table, error codes,
// notifications, /healthz. The tool definitions, their implementations and
// who the caller is (read from request headers) stay with the component.
package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
)

// ProtocolVersion is the MCP revision the server speaks.
const ProtocolVersion = "2025-06-18"

// serverVersion is reported in serverInfo.
const serverVersion = "1.0.0"

// maxBodyBytes bounds a request body.
const maxBodyBytes = 1 << 20

// JSON-RPC error codes.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
)

// Request is a JSON-RPC request.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Response is a JSON-RPC response.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Error is a JSON-RPC error object.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ToolFunc runs one tool for caller C. It returns the text to hand the model
// and whether that text is an error (isError in the MCP result).
type ToolFunc[C any] func(ctx context.Context, caller C, args json.RawMessage) (text string, isError bool)

// Server is an MCP server whose tools are called on behalf of a caller of
// type C. Construct it as a literal; every field is required (a nil Caller
// panics on the first request).
type Server[C any] struct {
	// Name is the serverInfo name reported by initialize.
	Name string
	// Definitions is returned verbatim as tools/list's "tools" array.
	Definitions any
	// Tools maps a tool name to its implementation.
	Tools map[string]ToolFunc[C]
	// Caller reads who presented the request. It must take identity from
	// headers only, never from a tool argument a model could choose.
	Caller func(*http.Request) C
}

// Handler serves GET /healthz and POST /mcp.
func (s *Server[C]) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /mcp", s.handleMCP)
	return mux
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	writeJSON(w, http.StatusOK, Response{JSONRPC: "2.0", ID: id, Error: &Error{Code: code, Message: message}})
}

func (s *Server[C]) handleMCP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	if err != nil {
		writeError(w, nil, CodeParseError, "could not read the request body")
		return
	}
	var req Request
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, nil, CodeParseError, "invalid JSON-RPC request")
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		writeError(w, req.ID, CodeInvalidRequest, `need {"jsonrpc":"2.0","method":...}`)
		return
	}

	// A NOTIFICATION carries no id and gets no response body.
	isNotification := len(req.ID) == 0 || string(req.ID) == "null"
	if req.Method == "notifications/initialized" || req.Method == "notifications/cancelled" {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	result, rpcErr := s.dispatch(r.Context(), s.Caller(r), req.Method, req.Params)
	if isNotification {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if rpcErr != nil {
		writeError(w, req.ID, rpcErr.Code, rpcErr.Message)
		return
	}
	writeJSON(w, http.StatusOK, Response{JSONRPC: "2.0", ID: req.ID, Result: result})
}

// dispatch is the whole method table.
func (s *Server[C]) dispatch(ctx context.Context, who C, method string, params json.RawMessage) (any, *Error) {
	switch method {
	case "initialize":
		return map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": s.Name, "version": serverVersion},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.Definitions}, nil
	case "tools/call":
		return s.callTool(ctx, who, params)
	default:
		return nil, &Error{Code: CodeMethodNotFound, Message: "unknown method " + method}
	}
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func (s *Server[C]) callTool(ctx context.Context, who C, raw json.RawMessage) (any, *Error) {
	var p toolCallParams
	if err := json.Unmarshal(raw, &p); err != nil || p.Name == "" {
		return nil, &Error{Code: CodeInvalidParams, Message: `need {"name":...,"arguments":{...}}`}
	}
	impl, ok := s.Tools[p.Name]
	if !ok {
		return nil, &Error{Code: CodeInvalidParams, Message: "unknown tool " + p.Name}
	}
	text, isErr := impl(ctx, who, p.Arguments)
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": isErr,
	}, nil
}
