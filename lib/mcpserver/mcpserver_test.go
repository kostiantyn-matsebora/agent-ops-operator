package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type who struct{ Token string }

func newTestServer() *Server[who] {
	return &Server[who]{
		Name:        "test-server",
		Definitions: []map[string]any{{"name": "echo"}},
		Tools: map[string]ToolFunc[who]{
			"echo": func(_ context.Context, c who, args json.RawMessage) (string, bool) {
				return c.Token + ":" + string(args), false
			},
			"fail": func(context.Context, who, json.RawMessage) (string, bool) { return "boom", true },
		},
		Caller: func(r *http.Request) who {
			return who{Token: strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")}
		},
	}
}

func post(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHandleMCP(t *testing.T) {
	h := newTestServer().Handler()
	cases := []struct {
		name       string
		body       string
		wantStatus int
		wantCode   int    // JSON-RPC error code, 0 for none
		contains   string // substring of the body
	}{
		{"initialize", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, 200, 0, `"name":"test-server"`},
		{"initialize version", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, 200, 0, ProtocolVersion},
		{"ping", `{"jsonrpc":"2.0","id":2,"method":"ping"}`, 200, 0, `"id":2`},
		{"tools/list", `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`, 200, 0, `"tools":[{"name":"echo"}]`},
		{"call forwards caller and args", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"echo","arguments":{"a":1}}}`, 200, 0, `tok:{\"a\":1}`},
		{"call reports isError", `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"fail"}}`, 200, 0, `"isError":true`},
		{"unknown tool", `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"nope"}}`, 200, CodeInvalidParams, "unknown tool nope"},
		{"call without name", `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{}}`, 200, CodeInvalidParams, ""},
		{"call with bad params", `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":"x"}`, 200, CodeInvalidParams, ""},
		{"unknown method", `{"jsonrpc":"2.0","id":8,"method":"bogus"}`, 200, CodeMethodNotFound, "unknown method bogus"},
		{"invalid json", `{`, 200, CodeParseError, "invalid JSON-RPC request"},
		{"wrong version", `{"jsonrpc":"1.0","id":9,"method":"ping"}`, 200, CodeInvalidRequest, ""},
		{"missing method", `{"jsonrpc":"2.0","id":9}`, 200, CodeInvalidRequest, ""},
		{"initialized notification", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, 202, 0, ""},
		{"cancelled notification with id", `{"jsonrpc":"2.0","id":1,"method":"notifications/cancelled"}`, 202, 0, ""},
		{"id-less request is a notification", `{"jsonrpc":"2.0","method":"ping"}`, 202, 0, ""},
		{"null id is a notification", `{"jsonrpc":"2.0","id":null,"method":"ping"}`, 202, 0, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := post(t, h, c.body)
			if rec.Code != c.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, c.wantStatus)
			}
			if c.wantStatus == 202 {
				if rec.Body.Len() != 0 {
					t.Fatalf("notification got a body: %s", rec.Body)
				}
				return
			}
			var resp Response
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("response not JSON: %v", err)
			}
			if resp.JSONRPC != "2.0" {
				t.Fatalf("jsonrpc = %q", resp.JSONRPC)
			}
			if c.wantCode == 0 && resp.Error != nil {
				t.Fatalf("unexpected error %+v", resp.Error)
			}
			if c.wantCode != 0 && (resp.Error == nil || resp.Error.Code != c.wantCode) {
				t.Fatalf("error = %+v, want code %d", resp.Error, c.wantCode)
			}
			if !strings.Contains(rec.Body.String(), c.contains) {
				t.Fatalf("body %s missing %q", rec.Body, c.contains)
			}
		})
	}
}

func TestOversizeBodyIsParseError(t *testing.T) {
	h := newTestServer().Handler()
	rec := post(t, h, `{"jsonrpc":"2.0","method":"ping","params":"`+strings.Repeat("a", maxBodyBytes)+`"}`)
	var resp Response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error == nil || resp.Error.Code != CodeParseError {
		t.Fatalf("error = %+v, want parse error", resp.Error)
	}
}

func TestHealthz(t *testing.T) {
	rec := httptest.NewRecorder()
	newTestServer().Handler().ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/healthz", http.NoBody))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("healthz = %d %s", rec.Code, rec.Body)
	}
}

func TestMCPRejectsGET(t *testing.T) {
	rec := httptest.NewRecorder()
	newTestServer().Handler().ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/mcp", http.NoBody))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /mcp = %d, want 405", rec.Code)
	}
}
