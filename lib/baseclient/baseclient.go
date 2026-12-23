// Package baseclient is the HTTP transport mechanics the contract client
// libraries (managerclient, channelclient, stateclient, mcpclient, workclient)
// share: the bearer header, the JSON request builder, and the bounded,
// context-rich error a refused call returns. It owns NO retry policy and no
// contract type — each client keeps its own, because they differ on purpose
// (none, dial-refused, exponential, definitive-rejection).
package baseclient

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// MaxErrorBody bounds how much of a refusal's body an error carries.
const MaxErrorBody = 4 << 10

// SetBearer sets the bearer Authorization header on req.
func SetBearer(req *http.Request, token string) {
	req.Header.Set("Authorization", "Bearer "+token)
}

// NewJSONRequest builds a request to url carrying the bearer token. A non-nil
// payload is sent as the body with a JSON Content-Type.
func NewJSONRequest(ctx context.Context, method, url string, payload []byte, token string) (*http.Request, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, fmt.Errorf("build %s %s request: %w", method, url, err)
	}
	SetBearer(req, token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// ReadErrorBody reads at most MaxErrorBody bytes of r, whitespace-trimmed, for
// embedding in an error message. A read failure yields what was read so far.
func ReadErrorBody(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, MaxErrorBody))
	return strings.TrimSpace(string(b))
}

// StatusError is the "<method> <path>: <status> <body>" error for a refused
// call, with the body truncated to MaxErrorBody.
func StatusError(method, path string, status int, body io.Reader) error {
	return fmt.Errorf("%s %s: %d %s", method, path, status, ReadErrorBody(body))
}

// IsRefused reports whether status is a 4xx/5xx answer (>= 400).
func IsRefused(status int) bool { return status >= http.StatusBadRequest }
