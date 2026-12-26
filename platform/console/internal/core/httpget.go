package core

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// errorBodyMax bounds how much of a refusal's body an apiError carries.
const errorBodyMax = 4 << 10

// getRequest is what bearerGet is asked for. timeout bounds this one call, so a
// backend that dials mid-rollout and never answers fails and retries instead of
// blocking its caller for ever. 0 leaves it unbounded, which a watch relies on:
// it sits open until the caller's ctx ends.
type getRequest struct {
	url, token, accept string
	timeout            time.Duration
}

// bearerGet issues one GET with an optional bearer token and returns the
// response for the caller to close, or an *apiError for a 4xx/5xx answer. The
// Kubernetes client and the manager's state client share it: both are "read a
// JSON document or an event stream, tell a lost grant (403) from an expired
// watch (410)".
func bearerGet(ctx context.Context, base *http.Client, g getRequest) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.url, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build GET %s: %w", g.url, err)
	}
	if g.token != "" {
		req.Header.Set(headerAuthorization, bearerPrefix+g.token)
	}
	req.Header.Set(headerAccept, g.accept)
	client := base
	if g.timeout > 0 {
		c := *base
		c.Timeout = g.timeout
		client = &c
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", g.url, err)
	}
	if resp.StatusCode >= http.StatusBadRequest {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, errorBodyMax))
		_ = resp.Body.Close()
		return nil, &apiError{Code: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}
	return resp, nil
}
