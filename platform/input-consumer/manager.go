package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	claimWaitSeconds  = 25
	claimSlack        = 10 * time.Second
	callTimeout       = 30 * time.Second
	maxResponseBytes  = 4 << 20
	maxErrorBodyBytes = 1 << 10
	pathWork          = "/work"
	pathWorkRenew     = "/work/renew"
	pathWorkDone      = "/work/done"
	pathWorkFailed    = "/work/failed"
	contentTypeJSON   = "application/json"
	headerContentType = "Content-Type"
)

var (
	// ErrClaimLost means the manager no longer holds this consumer's claim on
	// the run (409), or the conversation is gone (404).
	ErrClaimLost = errors.New("claim lost")
	// ErrRefused means the manager will never serve this consumer, so asking
	// again changes nothing (a 400, such as an unsupported contract version).
	ErrRefused = errors.New("manager refused the claim")
	// ErrBadReport means the harness's report is not a JSON object, so no
	// resend can deliver it.
	ErrBadReport = errors.New("report is not a JSON object")
)

// response is one answer with its body bounded.
type response struct {
	Status int
	Body   []byte
	Header http.Header
}

// StatusError is a non-2xx answer, kept whole so a caller can tell a verdict
// from an outage.
type StatusError struct {
	Path   string
	Status int
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s answered %d: %s", e.Path, e.Status, e.Body)
}

// httpManager speaks the manager's work endpoints for one conversation and one
// consumer identity. The lease token never reaches this process: the manager
// resolves it from the run id and the consumer.
type httpManager struct {
	base     string
	convo    string
	consumer string
	client   *http.Client
}

func newHTTPManager(cfg config) *httpManager {
	return &httpManager{
		base: cfg.controlURL, convo: cfg.convo, consumer: cfg.consumer,
		client: &http.Client{},
	}
}

// Claim long-polls for the next input. It returns false when the wait ended
// with nothing to do.
func (m *httpManager) Claim(ctx context.Context) (Unit, bool, error) {
	q := url.Values{}
	q.Set("convo", m.convo)
	q.Set("pod", m.consumer)
	q.Set("consumer", m.consumer)
	q.Set("wait", strconv.Itoa(claimWaitSeconds))
	ctx, cancel := context.WithTimeout(ctx, claimWaitSeconds*time.Second+claimSlack)
	defer cancel()
	resp, err := m.do(ctx, http.MethodGet, pathWork+"?"+q.Encode(), nil)
	status, body := resp.Status, resp.Body
	switch {
	case err != nil:
		return Unit{}, false, err
	case status == http.StatusNoContent:
		return Unit{}, false, nil
	case status == http.StatusBadRequest:
		return Unit{}, false, fmt.Errorf("%w: %s", ErrRefused, sanitize(string(body)))
	case status != http.StatusOK:
		return Unit{}, false, &StatusError{Path: pathWork, Status: status, Body: sanitize(string(body))}
	}
	u, err := parseUnit(body)
	return u, err == nil, err
}

// Renew extends the claim and returns the lease the manager now applies.
func (m *httpManager) Renew(ctx context.Context, u Unit) (int, error) {
	resp, err := m.post(ctx, pathWorkRenew, map[string]any{
		"convo": m.convo, "runId": u.RunID, "consumer": m.consumer,
	})
	if err != nil {
		return 0, err
	}
	status, body := resp.Status, resp.Body
	switch status {
	case http.StatusOK:
		var out struct {
			LeaseMs int `json:"leaseMs"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			return 0, fmt.Errorf("decode renew answer: %w", err)
		}
		return out.LeaseMs, nil
	case http.StatusConflict, http.StatusNotFound:
		return 0, fmt.Errorf("%w: %s", ErrClaimLost, sanitize(string(body)))
	default:
		return 0, &StatusError{Path: pathWorkRenew, Status: status, Body: sanitize(string(body))}
	}
}

// Done delivers the harness's report, adding the fields the manager keys it by.
// The consumer is named so the manager can refuse a report for a claim this
// consumer no longer holds (409, a definitive answer: it is not retried).
func (m *httpManager) Done(ctx context.Context, u Unit, report json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(report, &fields); err != nil || fields == nil {
		return ErrBadReport
	}
	fields["convo"] = mustMarshal(m.convo)
	fields["runId"] = mustMarshal(u.RunID)
	fields["consumer"] = mustMarshal(m.consumer)
	return m.expectOK(ctx, pathWorkDone, fields)
}

// Failed fails the claim. The request carries no delay: the manager chooses it.
func (m *httpManager) Failed(ctx context.Context, u Unit, reason FailReason, detail string) error {
	body := map[string]any{
		"convo": m.convo, "runId": u.RunID, "consumer": m.consumer, "reason": string(reason),
	}
	if detail != "" {
		body["detail"] = detail
	}
	return m.expectOK(ctx, pathWorkFailed, body)
}

func (m *httpManager) expectOK(ctx context.Context, path string, body any) error {
	resp, err := m.post(ctx, path, body)
	if err != nil {
		return err
	}
	if resp.Status/100 != 2 {
		return &StatusError{Path: path, Status: resp.Status, Body: sanitize(string(resp.Body))}
	}
	return nil
}

func (m *httpManager) post(ctx context.Context, path string, body any) (response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return response{}, fmt.Errorf("encode %s body: %w", path, err)
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return m.do(ctx, http.MethodPost, path, raw)
}

func (m *httpManager) do(ctx context.Context, method, path string, body []byte) (response, error) {
	return doRequest(ctx, m.client, method, m.base+path, body)
}

// doRequest performs one request and returns the status with a bounded body.
func doRequest(ctx context.Context, c *http.Client, method, target string, body []byte) (response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return response{}, fmt.Errorf("build %s %s: %w", method, target, err)
	}
	if body != nil {
		req.Header.Set(headerContentType, contentTypeJSON)
	}
	resp, err := c.Do(req)
	if err != nil {
		return response{}, fmt.Errorf("%s %s: %w", method, target, err)
	}
	defer func() { _ = resp.Body.Close() }()
	limit := int64(maxResponseBytes)
	if resp.StatusCode >= http.StatusMultipleChoices {
		limit = maxErrorBodyBytes
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return response{}, fmt.Errorf("read %s %s: %w", method, target, err)
	}
	return response{Status: resp.StatusCode, Body: data, Header: resp.Header}, nil
}

func mustMarshal(v string) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
