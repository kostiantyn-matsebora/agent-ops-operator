// Package mcpclient is the generic token-forwarding HTTP client an MCP server
// uses to reach its backend (the manager's /coordinate/* surface, or a vendor
// REST API). It decides nothing: every call carries exactly the bearer token
// the caller presented, and every non-2xx answer is returned as an Error
// carrying the backend's own status and body, so a tool call reports the
// backend's refusal verbatim rather than inventing its own.
package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/baseclient"
)

// Client forwards calls to one backend, carrying the caller's own token.
type Client struct {
	BaseURL string
	HTTP    *http.Client
	// Name labels the backend in an Error's message ("manager", "pulse").
	Name string
}

// New builds a forwarding client with a timeout suited to a tool call.
func New(baseURL, name string) *Client {
	return &Client{BaseURL: baseURL, Name: name, HTTP: &http.Client{Timeout: 15 * time.Second}}
}

// Error is a non-2xx response from the backend, carrying its status and body so
// callers can surface the backend's own refusal reason.
type Error struct {
	Status int
	Body   string
	Name   string
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s refused (%d): %s", e.Name, e.Status, e.Body)
}

// Get sends a GET to path with query, decoding a 2xx response into out (nil to
// discard it). token is forwarded unchanged as the bearer; empty means no
// Authorization header is set at all, leaving the backend to decide.
func (c *Client) Get(ctx context.Context, path string, query url.Values, token string, out any) error {
	u := c.BaseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, http.NoBody)
	if err != nil {
		return fmt.Errorf("build GET %s request: %w", path, err)
	}
	return c.do(req, token, out)
}

// Post sends body as a JSON POST to path, decoding a 2xx response into out (nil
// to discard it).
func (c *Client) Post(ctx context.Context, path, token string, body any, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encode POST %s body: %w", path, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("build POST %s request: %w", path, err)
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(req, token, out)
}

func (c *Client) do(req *http.Request, token string, out any) error {
	if token != "" {
		baseclient.SetBearer(req, token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("%s request: %w", c.Name, err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read %s response: %w", c.Name, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &Error{Status: resp.StatusCode, Body: string(respBody), Name: c.Name}
	}
	if out == nil || len(respBody) == 0 {
		return nil
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return fmt.Errorf("decode %s response: %w", c.Name, err)
	}
	return nil
}
