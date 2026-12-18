// Package runtimehost serves the run API of the runtime contract for a vendor
// harness: POST /run, GET /run/{runId}, POST /run/{runId}/cancel, GET /ready
// and POST /shutdown. The harness implements Harness and nothing else. It
// never polls, heartbeats, times out or speaks to the manager, because the
// input-consumer container owns all of that.
//
// This package is not published. It is a local module, reached by `replace`
// in a consumer's go.mod and, in an image, by a named build context.
package runtimehost

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"
)

// Run states, as GET /run/{runId} reports them.
const (
	StateRunning   = "running"
	StateCompleted = "completed"
	StateFailed    = "failed"
)

// Failure reasons a run that produced no report carries.
const (
	ReasonCancelled    = "cancelled"
	ReasonHarnessError = "harness-error"
)

// DefaultAddr is where the run API listens when RUN_API_ADDR is unset.
const DefaultAddr = "127.0.0.1:8090"

// DefaultCancelSettle is how long a cancel lets the harness return before the
// process exits. One value for every implementation of the library: the
// conformance suite (platform/manager/test/conformance/runapi_test.go) holds
// the Node and Go hosts to it. It is a mechanical constant, not a grace period
// for the harness's work. WithCancelSettle overrides it for a test harness
// only — no shipped runtime calls it, and the cancel call itself carries no
// such value.
const DefaultCancelSettle = 5 * time.Second

const (
	addrEnv           = "RUN_API_ADDR"
	maxRunBody        = 8 << 20
	defaultRetryAfter = 2 * time.Second
	readHeaderTimeout = 10 * time.Second
	// shutdownDrainTimeout bounds http.Server.Shutdown's wait for an inflight
	// request to finish once the process context is done. Unrelated to
	// readHeaderTimeout, which only guards a slow request header.
	shutdownDrainTimeout = 10 * time.Second
)

// Harness is one vendor's execution of work units.
type Harness interface {
	// Ready returns nil once the harness's context is usable.
	Ready(ctx context.Context) error
	// Execute runs one unit, the work unit JSON exactly as the manager sent
	// it. Cancelling ctx is the cancel, and Execute must then return. An
	// error means the unit could not be executed, and a Report with status
	// failed means it ran and the agent failed.
	Execute(ctx context.Context, unit json.RawMessage) (Report, error)
}

// Option configures a Host.
type Option func(*Host)

// WithRetryAfter sets the Retry-After the run API advertises.
func WithRetryAfter(d time.Duration) Option { return func(h *Host) { h.retryAfter = d } }

// WithCancelSettle sets how long a cancel lets the harness return before the
// process exits. It is a scheduling settle, not a grace period for the
// harness's work, and a test-harness-only seam — no shipped runtime calls it.
func WithCancelSettle(d time.Duration) Option { return func(h *Host) { h.cancelSettle = d } }

// WithExit replaces os.Exit, for tests.
func WithExit(exit func(code int)) Option { return func(h *Host) { h.exit = exit } }

// Host serves the run API in front of one Harness. It holds one run at a time
// and the latest terminal state.
type Host struct {
	harness      Harness
	retryAfter   time.Duration
	cancelSettle time.Duration
	exit         func(int)

	mu  sync.Mutex
	cur *run
}

// run is one run id's state. Fields after done are guarded by Host.mu.
type run struct {
	id string
	// ctx is set only for a run admit itself started, execute's argument.
	ctx    context.Context
	cancel context.CancelFunc
	// done closes when Execute has returned, whatever the status reads.
	done chan struct{}

	state  string
	reason string
	detail string
	report *Report
}

// New returns a Host over h.
func New(h Harness, opts ...Option) *Host {
	host := &Host{harness: h, retryAfter: defaultRetryAfter, cancelSettle: DefaultCancelSettle, exit: os.Exit}
	for _, o := range opts {
		o(host)
	}
	return host
}

// AddrFromEnv reads RUN_API_ADDR, defaulting to loopback.
func AddrFromEnv() string {
	if v := os.Getenv(addrEnv); v != "" {
		return v
	}
	return DefaultAddr
}

// Handler is the run API.
func (h *Host) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /run", h.handleStart)
	mux.HandleFunc("GET /run/{runId}", h.handleStatus)
	mux.HandleFunc("POST /run/{runId}/cancel", h.handleCancel)
	mux.HandleFunc("GET /ready", h.handleReady)
	mux.HandleFunc("POST /shutdown", h.handleShutdown)
	return mux
}

// ListenAndServe serves the run API on addr until ctx ends or the listener
// fails. Ending it cancels a running unit.
func (h *Host) ListenAndServe(ctx context.Context, addr string) error {
	loopback, err := loopbackAddr(addr)
	if err != nil {
		return err
	}
	var lc net.ListenConfig
	lis, err := lc.Listen(ctx, "tcp", loopback)
	if err != nil {
		return fmt.Errorf("run api listen %s: %w", addr, err)
	}
	return h.Serve(ctx, lis)
}

// loopbackAddr returns addr with an empty host read as 127.0.0.1, and refuses
// any host that is not loopback: the run API has no authentication, so it is
// served on loopback only, as the Node host does.
func loopbackAddr(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("run api address %q is not host:port: %w", addr, err)
	}
	if host == "" {
		host = "127.0.0.1"
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return "", fmt.Errorf("run api address %q is not loopback: the run API is served on loopback only", addr)
	}
	return net.JoinHostPort(host, port), nil
}

// Serve serves the run API on lis. See ListenAndServe.
func (h *Host) Serve(ctx context.Context, lis net.Listener) error {
	srv := &http.Server{Handler: h.Handler(), ReadHeaderTimeout: readHeaderTimeout}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(lis) }()
	select {
	case err := <-errc:
		return fmt.Errorf("run api: %w", err)
	case <-ctx.Done():
		h.awaitSettle(h.cancelCurrent())
		shutdownCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), shutdownDrainTimeout)
		defer stop()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("run api shutdown: %w", err)
		}
		return nil
	}
}

type startRequest struct {
	RunID string          `json:"runId"`
	Unit  json.RawMessage `json:"unit"`
}

type statusBody struct {
	RunID  string  `json:"runId"`
	State  string  `json:"state"`
	Reason string  `json:"reason,omitempty"`
	Detail string  `json:"detail,omitempty"`
	Report *Report `json:"report,omitempty"`
}

func (h *Host) handleStart(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRunBody)
	var req startRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if req.RunID == "" {
		writeError(w, http.StatusBadRequest, "runId required")
		return
	}
	if !isJSONObject(req.Unit) {
		writeError(w, http.StatusBadRequest, "unit must be a JSON object")
		return
	}
	held, verdict, readyErr := h.admit(r.Context(), req.RunID)
	switch verdict {
	case admitNotReady:
		writeError(w, http.StatusServiceUnavailable, "not ready: "+readyErr.Error())
	case admitReattach:
		h.writeAccepted(w, held)
	case admitBusy:
		writeJSON(w, http.StatusConflict, map[string]string{"error": "busy", "runId": held.id})
	case admitStart:
		//nolint:contextcheck // the run outlives this request, so its context is deliberately not derived from it
		go h.execute(held.ctx, held, req.Unit)
		h.writeAccepted(w, held)
	}
}

// admitVerdict is what a POST /run came to.
type admitVerdict int

const (
	// admitStart accepted a new run, whose context the caller executes in.
	admitStart admitVerdict = iota
	// admitReattach found the run id already held.
	admitReattach
	// admitBusy found a different run still executing.
	admitBusy
	// admitNotReady would have started a new run, but the harness is not ready.
	admitNotReady
)

// admitted reads h.cur under the lock the caller already holds, returning a
// reattach or busy verdict when one applies without starting anything.
func (h *Host) admitted(id string) (*run, admitVerdict, bool) {
	cur := h.cur
	if cur == nil {
		return nil, 0, false
	}
	if cur.id == id {
		return cur, admitReattach, true
	}
	if !isFinished(cur.done) {
		return cur, admitBusy, true
	}
	return nil, 0, false
}

// admit decides a POST /run. For admitReattach and admitBusy the run
// returned is the one held. The harness is asked for readiness only when a
// new run would otherwise be admitted — a reattach or a busy answer never
// depends on it, and h.mu is released for that call so a status read or a
// cancel of an unrelated run is never blocked behind it. A started run's own
// ctx is execute's argument.
func (h *Host) admit(ctx context.Context, id string) (*run, admitVerdict, error) {
	h.mu.Lock()
	r, v, ok := h.admitted(id)
	h.mu.Unlock()
	if ok {
		return r, v, nil
	}

	if err := h.harness.Ready(ctx); err != nil {
		return nil, admitNotReady, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	// Re-check: another admit may have started or reattached while Ready ran.
	if r, v, ok = h.admitted(id); ok {
		return r, v, nil
	}
	// context.Background: the run outlives the request that started it.
	runCtx, cancel := context.WithCancel(context.Background())
	r = &run{id: id, ctx: runCtx, cancel: cancel, done: make(chan struct{}), state: StateRunning}
	h.cur = r
	return r, admitStart, nil
}

// execute runs the harness and records the ending, unless a cancel already
// did. It owns closing run.done.
func (h *Host) execute(ctx context.Context, r *run, unit json.RawMessage) {
	defer close(r.done)
	defer r.cancel()
	report, err := h.harness.Execute(ctx, unit)
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.state != StateRunning {
		return
	}
	switch {
	case ctx.Err() != nil:
		r.state, r.reason = StateFailed, ReasonCancelled
	case err != nil:
		r.state, r.reason, r.detail = StateFailed, ReasonHarnessError, err.Error()
	default:
		trimmed := report.Trim()
		r.state, r.report = StateCompleted, &trimmed
	}
}

func (h *Host) handleStatus(w http.ResponseWriter, r *http.Request) {
	cur := h.lookup(r.PathValue("runId"))
	if cur == nil {
		writeError(w, http.StatusNotFound, "unknown run")
		return
	}
	h.mu.Lock()
	body := h.snapshot(cur)
	h.mu.Unlock()
	if body.State == StateRunning {
		w.Header().Set("Retry-After", h.retryAfterSeconds())
	}
	writeJSON(w, http.StatusOK, body)
}

func (h *Host) handleCancel(w http.ResponseWriter, r *http.Request) {
	cur := h.lookup(r.PathValue("runId"))
	if cur == nil {
		writeError(w, http.StatusNotFound, "unknown run")
		return
	}
	h.mu.Lock()
	if cur.state != StateRunning {
		body := h.snapshot(cur)
		h.mu.Unlock()
		writeJSON(w, http.StatusOK, body)
		return
	}
	cur.state, cur.reason = StateFailed, ReasonCancelled
	body := h.snapshot(cur)
	h.mu.Unlock()
	cur.cancel()
	writeJSON(w, http.StatusAccepted, body)
	flush(w)
	// Off the handler: the answer is complete only when the handler returns,
	// and a cancel answered once the process is already gone is no answer.
	go h.exitUnlessStopped(cur)
}

// exitUnlessStopped ends the process when the harness is still executing after
// a cancel. The cancel is already answered and the manager sees the pod gone.
func (h *Host) exitUnlessStopped(r *run) {
	select {
	case <-r.done:
		return
	case <-time.After(h.cancelSettle):
	}
	h.exit(1)
}

func (h *Host) handleReady(w http.ResponseWriter, r *http.Request) {
	if err := h.harness.Ready(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "not ready: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (h *Host) handleShutdown(w http.ResponseWriter, _ *http.Request) {
	cur := h.cancelCurrent()
	writeJSON(w, http.StatusOK, map[string]string{"status": "shutting down"})
	flush(w)
	// Off the handler, as handleCancel's own exit is: the answer is already
	// complete once flushed, but a run this just cancelled may still be
	// unwinding, and exiting under it would cut that off rather than the
	// answer.
	go h.exitAfterSettle(cur)
}

// exitAfterSettle ends the process once r, already cancelled by the caller,
// has had cancelSettle to return, or at once when r is nil. Unlike
// exitUnlessStopped, it always exits: a shutdown is not an error either way.
func (h *Host) exitAfterSettle(r *run) {
	h.awaitSettle(r)
	h.exit(0)
}

// awaitSettle waits for r, already cancelled by the caller, to return or for
// cancelSettle to pass, or returns at once when r is nil. The execute
// goroutine it waits on holds no lock, so this never deadlocks against it.
func (h *Host) awaitSettle(r *run) {
	if r == nil {
		return
	}
	select {
	case <-r.done:
	case <-time.After(h.cancelSettle):
	}
}

// cancelCurrent cancels whatever is executing and returns it, or nil.
func (h *Host) cancelCurrent() *run {
	h.mu.Lock()
	cur := h.cur
	h.mu.Unlock()
	if cur != nil {
		cur.cancel()
	}
	return cur
}

func (h *Host) lookup(id string) *run {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cur == nil || h.cur.id != id {
		return nil
	}
	return h.cur
}

// snapshot copies a run's state. The caller holds h.mu.
func (h *Host) snapshot(r *run) statusBody {
	return statusBody{RunID: r.id, State: r.state, Reason: r.reason, Detail: r.detail, Report: r.report}
}

func (h *Host) writeAccepted(w http.ResponseWriter, r *run) {
	h.mu.Lock()
	state := r.state
	h.mu.Unlock()
	w.Header().Set("Location", "/run/"+r.id)
	w.Header().Set("Retry-After", h.retryAfterSeconds())
	writeJSON(w, http.StatusAccepted, map[string]string{"runId": r.id, "state": state})
}

func (h *Host) retryAfterSeconds() string {
	return strconv.Itoa(max(1, int(h.retryAfter/time.Second)))
}

func isFinished(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func isJSONObject(raw json.RawMessage) bool {
	var obj map[string]json.RawMessage
	return json.Unmarshal(raw, &obj) == nil && obj != nil
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	payload, err := json.Marshal(body)
	if err != nil {
		payload, status = []byte(`{"error":"internal error"}`), http.StatusInternalServerError
	}
	// A Content-Length makes the answer complete once written, so a process
	// that exits right after flushing (a shutdown, an ignored cancel) never
	// leaves the caller reading a chunked body that was cut off.
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(payload)+1))
	w.WriteHeader(status)
	// The status line is out. A write failure is the peer going away.
	_, _ = w.Write(append(payload, '\n'))
}

func flush(w http.ResponseWriter) {
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}
