package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// RunState is a run's state on the harness's run API.
type RunState string

const (
	StateRunning   RunState = "running"
	StateCompleted RunState = "completed"
	StateFailed    RunState = "failed"
)

// RunStatus is one reading of `GET /run/{runId}`. A completed run carries the
// harness's report, a failed one a reason and no report.
type RunStatus struct {
	State      RunState
	Reason     string
	Report     json.RawMessage
	RetryAfter time.Duration
}

var (
	// ErrRunUnknown means the harness holds no such run: it restarted and lost
	// the state, so the run is not running.
	ErrRunUnknown = errors.New("harness does not know the run")
	// ErrHarnessGone means nothing listens on the run API's loopback address:
	// the connection was refused, so the harness process is not running. A
	// timeout or a 5xx is not this — those are a harness that is slow or
	// unwell, and may still be running the work.
	ErrHarnessGone = errors.New("harness is not running")
)

// BusyError is the harness refusing a second run while one is running.
type BusyError struct{ RunID string }

func (e *BusyError) Error() string { return "harness is busy with run " + e.RunID }

const (
	pathRun      = "/run/"
	pathReady    = "/ready"
	pathShutdown = "/shutdown"
	harnessWait  = 15 * time.Second
	headerRetry  = "Retry-After"
)

// loopbackScheme is the harness run API's scheme: it is served in plain text on
// the pod's loopback interface, which never leaves the pod.
const loopbackScheme = "http"

// httpHarness is the harness's run API, served on loopback by the runtime-host
// library.
type httpHarness struct {
	base   string
	client *http.Client
}

func newHTTPHarness(addr string) *httpHarness {
	base := addr
	if !strings.Contains(base, "://") {
		base = (&url.URL{Scheme: loopbackScheme, Host: base}).String()
	}
	return &httpHarness{base: strings.TrimSuffix(base, "/"), client: &http.Client{}}
}

// Ready reports nil once the harness has its context restored.
func (h *httpHarness) Ready(ctx context.Context) error {
	resp, err := h.call(ctx, http.MethodGet, pathReady, nil)
	if err != nil {
		return err
	}
	if resp.Status != http.StatusOK {
		return &StatusError{Path: pathReady, Status: resp.Status, Body: sanitize(string(resp.Body))}
	}
	return nil
}

// Start posts the unit. The run id is the harness's idempotency key, so a
// repeat of a run it already holds reattaches instead of starting again.
func (h *httpHarness) Start(ctx context.Context, u Unit) (time.Duration, error) {
	body, err := json.Marshal(struct {
		RunID string          `json:"runId"`
		Unit  json.RawMessage `json:"unit"`
	}{u.RunID, u.Raw})
	if err != nil {
		return 0, fmt.Errorf("encode run request: %w", err)
	}
	resp, err := h.call(ctx, http.MethodPost, "/run", body)
	if err != nil {
		return 0, err
	}
	switch resp.Status {
	case http.StatusAccepted, http.StatusOK:
		return retryAfter(resp.Header), nil
	case http.StatusConflict:
		return 0, busyFrom(resp)
	default:
		return 0, &StatusError{Path: "/run", Status: resp.Status, Body: sanitize(string(resp.Body))}
	}
}

func busyFrom(resp response) error {
	var b struct {
		RunID string `json:"runId"`
	}
	if err := json.Unmarshal(resp.Body, &b); err != nil || b.RunID == "" {
		return &StatusError{Path: "/run", Status: resp.Status, Body: sanitize(string(resp.Body))}
	}
	return &BusyError{RunID: b.RunID}
}

// Status reads a run. An unknown run is ErrRunUnknown.
func (h *httpHarness) Status(ctx context.Context, runID string) (RunStatus, error) {
	resp, err := h.call(ctx, http.MethodGet, pathRun+runID, nil)
	if err != nil {
		return RunStatus{}, err
	}
	switch resp.Status {
	case http.StatusOK:
		return decodeStatus(resp)
	case http.StatusNotFound:
		return RunStatus{}, ErrRunUnknown
	default:
		return RunStatus{}, &StatusError{Path: pathRun + runID, Status: resp.Status, Body: sanitize(string(resp.Body))}
	}
}

func decodeStatus(resp response) (RunStatus, error) {
	var b struct {
		State  RunState        `json:"state"`
		Reason string          `json:"reason"`
		Report json.RawMessage `json:"report"`
	}
	if err := json.Unmarshal(resp.Body, &b); err != nil {
		return RunStatus{}, fmt.Errorf("decode run status: %w", err)
	}
	switch b.State {
	case StateRunning, StateCompleted, StateFailed:
		return RunStatus{State: b.State, Reason: b.Reason, Report: b.Report, RetryAfter: retryAfter(resp.Header)}, nil
	default:
		return RunStatus{}, fmt.Errorf("run status carries unknown state %q", sanitize(string(b.State)))
	}
}

// Cancel asks the harness to stop a run. Cancelling a finished or unknown run
// changes nothing, so any 2xx is success.
func (h *httpHarness) Cancel(ctx context.Context, runID string) error {
	path := pathRun + runID + "/cancel"
	resp, err := h.call(ctx, http.MethodPost, path, []byte("{}"))
	if err != nil {
		return err
	}
	if resp.Status/100 != 2 {
		return &StatusError{Path: path, Status: resp.Status, Body: sanitize(string(resp.Body))}
	}
	return nil
}

// Shutdown stops the harness, whose process then exits 0.
func (h *httpHarness) Shutdown(ctx context.Context) error {
	resp, err := h.call(ctx, http.MethodPost, pathShutdown, []byte("{}"))
	if err != nil {
		return err
	}
	if resp.Status/100 != 2 {
		return &StatusError{Path: pathShutdown, Status: resp.Status, Body: sanitize(string(resp.Body))}
	}
	return nil
}

func (h *httpHarness) call(ctx context.Context, method, path string, body []byte) (response, error) {
	ctx, cancel := context.WithTimeout(ctx, harnessWait)
	defer cancel()
	resp, err := doRequest(ctx, h.client, method, h.base+path, body)
	if errors.Is(err, syscall.ECONNREFUSED) {
		return resp, fmt.Errorf("%w: %w", ErrHarnessGone, err)
	}
	return resp, err
}

// retryAfter reads whole seconds; an absent or malformed header is no hint.
func retryAfter(h http.Header) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(h.Get(headerRetry)))
	if err != nil || n < 0 {
		return 0
	}
	return time.Duration(n) * time.Second
}
