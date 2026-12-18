package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const waitLimit = 5 * time.Second

// recorder is the ordered event log fakes share, so a test can assert what
// happened before what across the manager and the harness.
type recorder struct {
	mu       sync.Mutex
	cond     *sync.Cond
	events   []string
	timedOut bool
}

func newRecorder(t *testing.T) *recorder {
	t.Helper()
	r := &recorder{}
	r.cond = sync.NewCond(&r.mu)
	timer := time.AfterFunc(waitLimit, func() {
		r.mu.Lock()
		r.timedOut = true
		r.cond.Broadcast()
		r.mu.Unlock()
	})
	t.Cleanup(func() { timer.Stop() })
	return r
}

func (r *recorder) add(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, fmt.Sprintf(format, args...))
	r.cond.Broadcast()
}

func (r *recorder) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

func (r *recorder) count(event string) int {
	n := 0
	for _, e := range r.all() {
		if e == event {
			n++
		}
	}
	return n
}

// waitCount blocks until the event has been recorded n times.
func (r *recorder) waitCount(t *testing.T, event string, n int) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	for !r.timedOut {
		got := 0
		for _, e := range r.events {
			if e == event {
				got++
			}
		}
		if got >= n {
			return
		}
		r.cond.Wait()
	}
	t.Fatalf("timed out waiting for %d x %q; events: %v", n, event, r.events)
}

// assertOrder fails unless the events appear in order, not necessarily adjacent.
func assertOrder(t *testing.T, got []string, want ...string) {
	t.Helper()
	i := 0
	for _, e := range got {
		if i < len(want) && e == want[i] {
			i++
		}
	}
	if i != len(want) {
		t.Fatalf("events %v do not contain %v in order", got, want)
	}
}

func assertAbsent(t *testing.T, got []string, prefix string) {
	t.Helper()
	for _, e := range got {
		if strings.HasPrefix(e, prefix) {
			t.Fatalf("unexpected %q in events %v", e, got)
		}
	}
}

// fakeClock keeps virtual time. Sleep advances it at once; After is a deadline
// that fires only when virtual time reaches it.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []fakeTimer
	sleeps []time.Duration
}

type fakeTimer struct {
	at time.Time
	ch chan time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Unix(1_700_000_000, 0)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	c.timers = append(c.timers, fakeTimer{at: c.now.Add(d), ch: ch})
	return ch
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	for _, tm := range c.timers {
		if !tm.at.After(c.now) {
			select {
			case tm.ch <- c.now:
			default:
			}
		}
	}
}

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("sleep: %w", err)
	}
	c.mu.Lock()
	c.sleeps = append(c.sleeps, d)
	c.mu.Unlock()
	c.advance(d)
	return nil
}

func (c *fakeClock) slept() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.sleeps)
}

type claimStep func(ctx context.Context) (Unit, bool, error)

// fakeManager is a scripted manager. Once its claim script runs out, Claim
// blocks until abandoned, like a long poll with nothing to serve.
type fakeManager struct {
	rec    *recorder
	mu     sync.Mutex
	claims []claimStep
	renew  func(u Unit) (int, error)

	doneErrs   []error
	failedErrs []error
	done       []json.RawMessage
	failed     []failCall
}

type failCall struct {
	Reason FailReason
	Detail string
}

func (m *fakeManager) Claim(ctx context.Context) (Unit, bool, error) {
	m.rec.add("claim")
	m.mu.Lock()
	var step claimStep
	if len(m.claims) > 0 {
		step, m.claims = m.claims[0], m.claims[1:]
	}
	m.mu.Unlock()
	if step == nil {
		return blockUntilAbandoned(ctx, m.rec)
	}
	return step(ctx)
}

func blockUntilAbandoned(ctx context.Context, rec *recorder) (Unit, bool, error) {
	<-ctx.Done()
	rec.add("claim-abandoned")
	return Unit{}, false, ctx.Err()
}

func give(u Unit) claimStep {
	return func(context.Context) (Unit, bool, error) { return u, true, nil }
}

func claimFails(err error) claimStep {
	return func(context.Context) (Unit, bool, error) { return Unit{}, false, err }
}

// lateUnit is a manager that claims an input for a pull at the very moment the
// pull is abandoned, and answers with it anyway.
func lateUnit(rec *recorder, u Unit) claimStep {
	return func(ctx context.Context) (Unit, bool, error) {
		<-ctx.Done()
		rec.add("claim-abandoned")
		return u, true, nil
	}
}

func (m *fakeManager) Renew(_ context.Context, u Unit) (int, error) {
	m.rec.add("renew")
	if m.renew != nil {
		return m.renew(u)
	}
	return u.LeaseMs, nil
}

func (m *fakeManager) Done(_ context.Context, _ Unit, report json.RawMessage) error {
	m.rec.add("done")
	m.mu.Lock()
	defer m.mu.Unlock()
	m.done = append(m.done, report)
	return popErr(&m.doneErrs)
}

func (m *fakeManager) Failed(_ context.Context, _ Unit, reason FailReason, detail string) error {
	m.rec.add("failed:%s", reason)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failed = append(m.failed, failCall{reason, detail})
	return popErr(&m.failedErrs)
}

func popErr(errs *[]error) error {
	if len(*errs) == 0 {
		return nil
	}
	err := (*errs)[0]
	*errs = (*errs)[1:]
	return err
}

// fakeHarness serves scripted run statuses: `before` until a cancel arrives,
// `after` from then on. The last entry of a script repeats.
type fakeHarness struct {
	rec         *recorder
	mu          sync.Mutex
	readyErrs   int
	before      []RunStatus
	after       []RunStatus
	cancelled   bool
	idx         int
	startErr    []error
	startRetry  time.Duration
	shutdownErr error
	started     []string
}

func running(retryAfter time.Duration) RunStatus {
	return RunStatus{State: StateRunning, RetryAfter: retryAfter}
}

func completedWith(report string) RunStatus {
	return RunStatus{State: StateCompleted, Report: json.RawMessage(report)}
}

func failedRun(reason string) RunStatus { return RunStatus{State: StateFailed, Reason: reason} }

func (h *fakeHarness) Ready(context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rec.add("ready")
	if h.readyErrs > 0 {
		h.readyErrs--
		return errors.New("not ready yet")
	}
	return nil
}

func (h *fakeHarness) Start(_ context.Context, u Unit) (time.Duration, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rec.add("start:%s", u.RunID)
	h.started = append(h.started, u.RunID)
	if err := popErr(&h.startErr); err != nil {
		return 0, err
	}
	// A new run replaces the host's retained state, as the run API does.
	h.cancelled, h.idx = false, 0
	return h.startRetry, nil
}

func (h *fakeHarness) Status(_ context.Context, runID string) (RunStatus, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	script := h.before
	if h.cancelled {
		script = h.after
	}
	if len(script) == 0 {
		h.rec.add("status:unknown")
		return RunStatus{}, ErrRunUnknown
	}
	st := script[min(h.idx, len(script)-1)]
	h.idx++
	if st.Reason == goneMarker {
		h.rec.add("status:gone")
		return RunStatus{}, fmt.Errorf("%w: connection refused", ErrHarnessGone)
	}
	if st.State == "" {
		h.rec.add("status:unreachable")
		return RunStatus{}, errors.New("request timed out")
	}
	h.rec.add("status:%s", st.State)
	return st, nil
}

func (h *fakeHarness) Cancel(_ context.Context, runID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rec.add("cancel:%s", runID)
	h.cancelled = true
	h.idx = 0
	return nil
}

func (h *fakeHarness) Shutdown(context.Context) error {
	h.rec.add("shutdown")
	return h.shutdownErr
}

func unit(runID string, leaseMs int) Unit {
	raw := fmt.Sprintf(`{"runId":%q,"leaseMs":%d,"prompt":"hello"}`, runID, leaseMs)
	return Unit{RunID: runID, LeaseMs: leaseMs, Raw: json.RawMessage(raw)}
}

func testSettings() settings {
	return settings{
		RunTimeout: time.Hour, IdleTTL: 10 * time.Minute, CancelWait: 30 * time.Second,
		CancelPoll: time.Second, ReadyPoll: time.Second, ClaimBackoff: 5 * time.Second,
		ReportDelay: 10 * time.Second, ReportTries: 3,
	}
}

// rig wires a Consumer to fakes and runs it in the background.
type rig struct {
	t      *testing.T
	rec    *recorder
	clk    *fakeClock
	mgr    *fakeManager
	hx     *fakeHarness
	c      *Consumer
	cancel context.CancelFunc
	errc   chan error
}

func newRig(t *testing.T) *rig {
	t.Helper()
	rec := newRecorder(t)
	r := &rig{t: t, rec: rec, clk: newFakeClock(), mgr: &fakeManager{rec: rec}, hx: &fakeHarness{rec: rec}}
	r.c = &Consumer{mgr: r.mgr, hx: r.hx, clk: r.clk, set: testSettings(), log: log.New(io.Discard, "", 0)}
	return r
}

func (r *rig) start() {
	r.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	r.errc = make(chan error, 1)
	r.t.Cleanup(cancel)
	go func() { r.errc <- r.c.Run(ctx) }()
}

func (r *rig) result() error {
	r.t.Helper()
	select {
	case err := <-r.errc:
		return err
	case <-time.After(waitLimit):
		r.t.Fatalf("Run did not return; events: %v", r.rec.all())
		return nil
	}
}

// idle lets the nth claim, a pull with nothing to serve, run into the idle
// limit, and returns what Run returned.
func (r *rig) idle(nthClaim int) error {
	r.t.Helper()
	r.rec.waitCount(r.t, "claim", nthClaim)
	r.clk.advance(r.c.set.IdleTTL)
	return r.result()
}

// stop ends the process the way a termination signal does.
func (r *rig) stop() error {
	r.t.Helper()
	r.cancel()
	return r.result()
}

// unreachable is a status read that times out: the harness may be alive.
func unreachable() RunStatus { return RunStatus{} }

// goneMarker scripts a refused connection: the harness process is not running.
const goneMarker = "<connection refused>"

func gone() RunStatus { return RunStatus{Reason: goneMarker} }
