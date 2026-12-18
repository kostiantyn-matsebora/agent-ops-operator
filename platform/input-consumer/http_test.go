package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// serverLog records the requests a fake server saw.
type serverLog struct {
	mu   sync.Mutex
	reqs []seen
}

type seen struct {
	Method, Path, Query string
	Body                map[string]any
}

func (l *serverLog) record(r *http.Request) seen {
	var body map[string]any
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &body)
	s := seen{r.Method, r.URL.Path, r.URL.RawQuery, body}
	l.mu.Lock()
	l.reqs = append(l.reqs, s)
	l.mu.Unlock()
	return s
}

func (l *serverLog) all() []seen {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]seen(nil), l.reqs...)
}

func testManager(t *testing.T, h http.HandlerFunc) (*httpManager, *serverLog) {
	t.Helper()
	sl := &serverLog{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sl.record(r)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return newHTTPManager(config{controlURL: srv.URL, convo: "convo-1", consumer: "pod-1"}), sl
}

func reply(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
}

func TestClaimAsksWithTheConsumerIdentityAndReadsTheUnit(t *testing.T) {
	t.Parallel()
	m, sl := testManager(t, reply(200, `{"runId":"r1","leaseMs":30000,"prompt":"p"}`))
	u, got, err := m.Claim(context.Background())
	if err != nil || !got || u.RunID != "r1" || u.LeaseMs != 30000 {
		t.Fatalf("Claim = %+v %v %v", u, got, err)
	}
	q := sl.all()[0].Query
	for _, want := range []string{"convo=convo-1", "pod=pod-1", "consumer=pod-1", "wait=25"} {
		if !strings.Contains(q, want) {
			t.Fatalf("query %q lacks %q", q, want)
		}
	}
}

func TestClaimAnswers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		h       http.HandlerFunc
		wantGot bool
		wantErr error
		anyErr  bool
	}{
		{"no content is no work", reply(204, ""), false, nil, false},
		{"a 400 is a refusal that never changes", reply(400, `{"error":"consumer required; this manager speaks runtime contract 6.0.0"}`), false, ErrRefused, false},
		{"a 500 is an outage to retry", reply(500, "boom"), false, nil, true},
		{"a unit with no lease cannot be supervised", reply(200, `{"runId":"r1"}`), false, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, _ := testManager(t, tc.h)
			_, got, err := m.Claim(context.Background())
			if got != tc.wantGot {
				t.Fatalf("got = %v", got)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr == nil && (err != nil) != tc.anyErr {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestClaimIsCancelledByItsContext(t *testing.T) {
	t.Parallel()
	arrived := make(chan struct{})
	m, _ := testManager(t, func(_ http.ResponseWriter, r *http.Request) {
		close(arrived)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, _, err := m.Claim(ctx); errc <- err }()
	<-arrived
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func assertStatusError(t *testing.T, err error, status int) {
	t.Helper()
	var se *StatusError
	if status != 0 && (!errors.As(err, &se) || se.Status != status) {
		t.Fatalf("err = %v, want a %d StatusError", err, status)
	}
}

func assertRenewBody(t *testing.T, body map[string]any) {
	t.Helper()
	if body["convo"] != "convo-1" || body["runId"] != "r1" || body["consumer"] != "pod-1" || len(body) != 3 {
		t.Fatalf("renew body %v: it must carry the run and the consumer and nothing else", body)
	}
}

func TestRenew(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		h       http.HandlerFunc
		want    int
		wantErr error
		status  int
	}{
		{"extended", reply(200, `{"leaseMs":12000}`), 12000, nil, 0},
		{"a lost claim", reply(409, `{"reason":"lease-lost"}`), 0, ErrClaimLost, 0},
		{"a run that is not the inflight one", reply(409, `{"reason":"wrong-run"}`), 0, ErrClaimLost, 0},
		{"a conversation that is gone", reply(404, ``), 0, ErrClaimLost, 0},
		{"an outage is not a lost claim", reply(503, `down`), 0, nil, 503},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, sl := testManager(t, tc.h)
			got, err := m.Renew(context.Background(), unit("r1", 9000))
			if got != tc.want {
				t.Fatalf("leaseMs = %d", got)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v", err)
			}
			assertStatusError(t, err, tc.status)
			assertRenewBody(t, sl.all()[0].Body)
		})
	}
}

func TestDoneForwardsTheReportWithItsConversationAndRun(t *testing.T) {
	t.Parallel()
	m, sl := testManager(t, reply(200, `{}`))
	err := m.Done(context.Background(), unit("r1", 9000),
		json.RawMessage(`{"status":"succeeded","turns":[{"model":"m"}],"runtimeContextId":"ctx-1","runId":"stale"}`))
	if err != nil {
		t.Fatal(err)
	}
	s := sl.all()[0]
	if s.Path != "/work/done" || s.Body["convo"] != "convo-1" || s.Body["runId"] != "r1" ||
		s.Body["status"] != "succeeded" || s.Body["runtimeContextId"] != "ctx-1" {
		t.Fatalf("done body %v", s.Body)
	}
	// The consumer is named so the manager can refuse a report for a claim this
	// consumer no longer holds.
	if s.Body["consumer"] != "pod-1" {
		t.Fatalf("done body %v, want the consumer that held the claim", s.Body)
	}
}

func TestDoneRefusesAReportThatIsNotAnObject(t *testing.T) {
	t.Parallel()
	m, sl := testManager(t, reply(200, `{}`))
	for _, report := range []string{`[]`, `null`, `"x"`, ``} {
		if err := m.Done(context.Background(), unit("r1", 9000), json.RawMessage(report)); !errors.Is(err, ErrBadReport) {
			t.Fatalf("Done(%q) = %v", report, err)
		}
	}
	if len(sl.all()) != 0 {
		t.Fatal("a bad report reached the wire")
	}
}

func TestFailedCarriesTheReasonAndNoDelay(t *testing.T) {
	t.Parallel()
	m, sl := testManager(t, reply(200, `{}`))
	if err := m.Failed(context.Background(), unit("r1", 9000), ReasonTimeout, "ran 1h"); err != nil {
		t.Fatal(err)
	}
	b := sl.all()[0].Body
	want := map[string]any{"convo": "convo-1", "runId": "r1", "consumer": "pod-1", "reason": "timeout", "detail": "ran 1h"}
	if len(b) != len(want) {
		t.Fatalf("failed body %v has fields beyond %v", b, want)
	}
	for k, v := range want {
		if b[k] != v {
			t.Fatalf("failed body %v", b)
		}
	}
	if err := m.Failed(context.Background(), unit("r1", 9000), ReasonTimeout, ""); err != nil {
		t.Fatal(err)
	}
	if _, has := sl.all()[1].Body["detail"]; has {
		t.Fatal("an empty detail was sent")
	}
}

func TestFailedAndDoneSurfaceTheManagersVerdict(t *testing.T) {
	t.Parallel()
	m, _ := testManager(t, reply(409, `{"reason":"lease-lost"}`))
	var se *StatusError
	if err := m.Failed(context.Background(), unit("r1", 9000), ReasonTimeout, ""); !errors.As(err, &se) || se.Status != 409 || !isDefinitive(err) {
		t.Fatalf("err = %v", err)
	}
}

func testHarness(t *testing.T, h http.HandlerFunc) (*httpHarness, *serverLog) {
	t.Helper()
	sl := &serverLog{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sl.record(r)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return newHTTPHarness(strings.TrimPrefix(srv.URL, "http://")), sl
}

func TestHarnessStartForwardsTheRawUnitUnderItsRunID(t *testing.T) {
	t.Parallel()
	h, sl := testHarness(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "/run/r1")
		w.Header().Set("Retry-After", "4")
		w.WriteHeader(http.StatusAccepted)
	})
	retry, err := h.Start(context.Background(), unit("r1", 9000))
	if err != nil || retry != 4*time.Second {
		t.Fatalf("Start = %v %v", retry, err)
	}
	s := sl.all()[0]
	inner, _ := s.Body["unit"].(map[string]any)
	if s.Path != "/run" || s.Body["runId"] != "r1" || inner["prompt"] != "hello" || inner["leaseMs"] == nil {
		t.Fatalf("run request %+v: the unit must be forwarded as the manager sent it", s)
	}
}

func TestHarnessStartBusy(t *testing.T) {
	t.Parallel()
	h, _ := testHarness(t, reply(409, `{"error":"busy","runId":"old"}`))
	var busy *BusyError
	if _, err := h.Start(context.Background(), unit("r1", 9000)); !errors.As(err, &busy) || busy.RunID != "old" {
		t.Fatalf("err = %v", err)
	}
	h, _ = testHarness(t, reply(409, `garbled`))
	if _, err := h.Start(context.Background(), unit("r1", 9000)); err == nil || errors.As(err, &busy) {
		t.Fatalf("err = %v, want a plain status error", err)
	}
}

type statusCase struct {
	name    string
	code    int
	body    string
	retry   string
	want    RunStatus
	wantErr error
	anyErr  bool
}

func (tc statusCase) assertOutcome(t *testing.T, got RunStatus, err error) {
	t.Helper()
	if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
		t.Fatalf("err = %v", err)
	}
	if tc.wantErr == nil && (err != nil) != tc.anyErr {
		t.Fatalf("err = %v", err)
	}
	want := tc.want
	if err == nil && (got.State != want.State || got.Reason != want.Reason ||
		got.RetryAfter != want.RetryAfter || string(got.Report) != string(want.Report)) {
		t.Fatalf("status %+v, want %+v", got, want)
	}
}

func TestHarnessStatus(t *testing.T) {
	t.Parallel()
	cases := []statusCase{
		{"running", 200, `{"runId":"r1","state":"running"}`, "2", RunStatus{State: StateRunning, RetryAfter: 2 * time.Second}, nil, false},
		{"completed with its report", 200, `{"state":"completed","report":{"status":"succeeded"}}`, "", RunStatus{State: StateCompleted, Report: json.RawMessage(`{"status":"succeeded"}`)}, nil, false},
		{"failed with a reason", 200, `{"state":"failed","reason":"cancelled"}`, "", RunStatus{State: StateFailed, Reason: "cancelled"}, nil, false},
		{"unknown run", 404, ``, "", RunStatus{}, ErrRunUnknown, false},
		{"unknown state", 200, `{"state":"weird"}`, "", RunStatus{}, nil, true},
		{"not JSON", 200, `<html>`, "", RunStatus{}, nil, true},
		{"a malformed Retry-After is no hint", 200, `{"state":"running"}`, "soon", RunStatus{State: StateRunning}, nil, false},
		{"a harness error", 500, `oops`, "", RunStatus{}, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, sl := testHarness(t, func(w http.ResponseWriter, _ *http.Request) {
				if tc.retry != "" {
					w.Header().Set("Retry-After", tc.retry)
				}
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte(tc.body))
			})
			got, err := h.Status(context.Background(), "r1")
			tc.assertOutcome(t, got, err)
			if p := sl.all()[0].Path; p != "/run/r1" {
				t.Fatalf("path %s", p)
			}
		})
	}
}

func TestHarnessCancelShutdownAndReady(t *testing.T) {
	t.Parallel()
	h, sl := testHarness(t, reply(202, `{}`))
	ctx := context.Background()
	if err := h.Cancel(ctx, "r1"); err != nil {
		t.Fatal(err)
	}
	if err := h.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.Ready(ctx); err == nil {
		t.Fatal("a 202 is not readiness")
	}
	got := sl.all()
	if got[0].Method != http.MethodPost || got[0].Path != "/run/r1/cancel" ||
		got[1].Method != http.MethodPost || got[1].Path != "/shutdown" || got[2].Path != "/ready" {
		t.Fatalf("requests %+v", got)
	}

	down, _ := testHarness(t, reply(503, ``))
	if err := down.Ready(ctx); err == nil {
		t.Fatal("a 503 is not ready")
	}
	if err := down.Cancel(ctx, "r1"); err == nil {
		t.Fatal("a refused cancel must surface")
	}
}

// TestRestartedConsumerReattachesOverHTTP drives two consumers, one after the
// other, against a fake manager and a fake host over real HTTP: the first is
// stopped while the run goes on, the second is handed the same unit and run id
// and must neither start the run twice nor lose the claim.
func TestRestartedConsumerReattachesOverHTTP(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var starts, reads, renews, dones int
	released := make(chan struct{})
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/ready":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/run":
			starts++ // a repeat of the same run id answers 202 and starts nothing
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusAccepted)
		case r.URL.Path == "/run/run-1":
			reads++
			select {
			case <-released:
				_, _ = w.Write([]byte(`{"state":"completed","report":{"status":"succeeded"}}`))
			default:
				_, _ = w.Write([]byte(`{"state":"running"}`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(host.Close)
	mgr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/work":
			if dones >= 1 { // nothing more to serve: hold the long poll open
				mu.Unlock()
				<-r.Context().Done()
				mu.Lock()
				return
			}
			_, _ = w.Write([]byte(`{"runId":"run-1","leaseMs":9000,"prompt":"p"}`))
		case "/work/renew":
			renews++
			_, _ = w.Write([]byte(`{"leaseMs":9000}`))
		case "/work/done":
			dones++
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(mgr.Close)

	build := func() (*Consumer, *fakeClock) {
		clk := newFakeClock()
		cfg := config{controlURL: mgr.URL, convo: "convo-1", consumer: "pod-1"}
		return &Consumer{
			mgr: newHTTPManager(cfg), hx: newHTTPHarness(host.URL), clk: clk,
			set: testSettings(), log: log.New(io.Discard, "", 0),
		}, clk
	}

	// First life: runs until the second poll, then the container "restarts".
	first, _ := build()
	ctx1, stop1 := context.WithCancel(context.Background())
	done1 := make(chan error, 1)
	go func() { done1 <- first.Run(ctx1) }()
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return reads >= 2 })
	stop1()
	if err := <-done1; !errors.Is(err, context.Canceled) {
		t.Fatalf("first life ended with %v", err)
	}

	// Second life: asks again, is handed the same unit, reattaches.
	close(released)
	second, clk2 := build()
	ctx2, stop2 := context.WithCancel(context.Background())
	t.Cleanup(stop2)
	done2 := make(chan error, 1)
	go func() { done2 <- second.Run(ctx2) }()
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return dones >= 1 })
	stop2()
	if err := <-done2; !errors.Is(err, context.Canceled) {
		t.Fatalf("second life ended with %v", err)
	}
	_ = clk2

	mu.Lock()
	defer mu.Unlock()
	if starts < 2 {
		t.Fatalf("expected the unit to be posted again for the reattach, starts=%d", starts)
	}
	if renews == 0 || dones != 1 {
		t.Fatalf("renews=%d dones=%d", renews, dones)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		runtimeGosched()
	}
}

func runtimeGosched() { runtime.Gosched() }

func TestHarnessThatRefusesTheConnectionIsGoneAndOneThatTimesOutIsNot(t *testing.T) {
	t.Parallel()
	dead := httptest.NewServer(http.NotFoundHandler())
	addr := strings.TrimPrefix(dead.URL, "http://")
	dead.Close() // nothing listens on the address any more: connection refused
	h := newHTTPHarness(addr)
	for name, call := range map[string]func() error{
		"status": func() error { _, err := h.Status(context.Background(), "r1"); return err },
		"cancel": func() error { return h.Cancel(context.Background(), "r1") },
		"start":  func() error { _, err := h.Start(context.Background(), unit("r1", 9000)); return err },
	} {
		if err := call(); !errors.Is(err, ErrHarnessGone) {
			t.Fatalf("%s on a closed port = %v, want ErrHarnessGone", name, err)
		}
	}

	slow, _ := testHarness(t, reply(503, `busy`))
	if _, err := slow.Status(context.Background(), "r1"); err == nil || errors.Is(err, ErrHarnessGone) {
		t.Fatalf("a 503 = %v, want an ordinary error: the harness is alive", err)
	}
}
