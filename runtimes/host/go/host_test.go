package runtimehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const waitFor = 5 * time.Second

// fakeHarness executes units the test controls. A unit blocks until the test
// sends on release, or until its context ends when honourCancel is set.
type fakeHarness struct {
	honourCancel bool
	readyErr     error
	report       Report
	err          error

	executions atomic.Int32
	started    chan json.RawMessage
	release    chan struct{}
	cancelled  chan struct{}
}

func newFake() *fakeHarness {
	return &fakeHarness{honourCancel: true, report: Report{Status: "succeeded", Result: "done"},
		started: make(chan json.RawMessage, 4), release: make(chan struct{}), cancelled: make(chan struct{}, 4)}
}

func (f *fakeHarness) Ready(context.Context) error { return f.readyErr }

func (f *fakeHarness) Execute(ctx context.Context, unit json.RawMessage) (Report, error) {
	f.executions.Add(1)
	f.started <- unit
	if f.honourCancel {
		select {
		case <-f.release:
		case <-ctx.Done():
			f.cancelled <- struct{}{}
			return Report{}, ctx.Err()
		}
	} else {
		<-f.release
	}
	return f.report, f.err
}

type exitRecorder struct{ codes chan int }

func newExitRecorder() *exitRecorder  { return &exitRecorder{codes: make(chan int, 4)} }
func (e *exitRecorder) exit(code int) { e.codes <- code }

func newTestHost(t *testing.T, h Harness, opts ...Option) (*Host, *httptest.Server) {
	t.Helper()
	host := New(h, append([]Option{WithCancelSettle(20 * time.Millisecond)}, opts...)...)
	srv := httptest.NewServer(host.Handler())
	t.Cleanup(srv.Close)
	return host, srv
}

// reply is what a request answered, with the body already read and closed.
type reply struct {
	StatusCode int
	Header     http.Header
}

func call(t *testing.T, srv *httptest.Server, method, path, body string) (reply, map[string]any) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return reply{StatusCode: resp.StatusCode, Header: resp.Header}, out
}

func startBody(id string) string { return `{"runId":"` + id + `","unit":{"promptText":"hi"}}` }

// awaitState waits on the status read for want, re-reading on a ticker until
// the deadline.
func awaitState(t *testing.T, srv *httptest.Server, id, want string) map[string]any {
	t.Helper()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(waitFor)
	defer deadline.Stop()
	for {
		_, body := call(t, srv, http.MethodGet, "/run/"+id, "")
		if body["state"] == want {
			return body
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("run %s never reached %s, last %v", id, want, body)
		}
	}
}

func awaitStarted(t *testing.T, f *fakeHarness) json.RawMessage {
	t.Helper()
	select {
	case u := <-f.started:
		return u
	case <-time.After(waitFor):
		t.Fatal("harness never started")
		return nil
	}
}

func TestARunIsStartedAndRead(t *testing.T) {
	f := newFake()
	_, srv := newTestHost(t, f)

	resp, body := call(t, srv, http.MethodPost, "/run", startBody("r1"))
	if resp.StatusCode != http.StatusAccepted || resp.Header.Get("Location") != "/run/r1" || resp.Header.Get("Retry-After") == "" || body["state"] != StateRunning {
		t.Fatalf("status=%d headers=%v body=%v", resp.StatusCode, resp.Header, body)
	}
	if unit := awaitStarted(t, f); !strings.Contains(string(unit), `"promptText":"hi"`) {
		t.Fatalf("the harness must get the unit as sent, got %s", unit)
	}
	resp, body = call(t, srv, http.MethodGet, "/run/r1", "")
	if resp.StatusCode != http.StatusOK || body["state"] != StateRunning || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("running read: %d %v %v", resp.StatusCode, resp.Header, body)
	}
	f.release <- struct{}{}
	done := awaitState(t, srv, "r1", StateCompleted)
	report, ok := done["report"].(map[string]any)
	if !ok || report["status"] != "succeeded" || report["result"] != "done" {
		t.Fatalf("report: %v", done)
	}
	if resp, _ = call(t, srv, http.MethodGet, "/run/r1", ""); resp.Header.Get("Retry-After") != "" {
		t.Error("a terminal read carries no Retry-After")
	}
}

func TestTheSameRunIDReattachesWithoutASecondRun(t *testing.T) {
	f := newFake()
	_, srv := newTestHost(t, f)
	call(t, srv, http.MethodPost, "/run", startBody("r1"))
	awaitStarted(t, f)

	resp, body := call(t, srv, http.MethodPost, "/run", startBody("r1"))
	if resp.StatusCode != http.StatusAccepted || resp.Header.Get("Location") != "/run/r1" || body["state"] != StateRunning {
		t.Fatalf("%d %v %v", resp.StatusCode, resp.Header, body)
	}
	f.release <- struct{}{}
	awaitState(t, srv, "r1", StateCompleted)
	resp, body = call(t, srv, http.MethodPost, "/run", startBody("r1"))
	if resp.StatusCode != http.StatusAccepted || body["state"] != StateCompleted {
		t.Fatalf("a reattach to a finished run reads its state: %d %v", resp.StatusCode, body)
	}
	if n := f.executions.Load(); n != 1 {
		t.Fatalf("executions=%d, want 1", n)
	}
}

func TestASecondConcurrentRunIsRefusedNamingTheRunningOne(t *testing.T) {
	f := newFake()
	_, srv := newTestHost(t, f)
	call(t, srv, http.MethodPost, "/run", startBody("r1"))
	awaitStarted(t, f)

	resp, body := call(t, srv, http.MethodPost, "/run", startBody("r2"))
	if resp.StatusCode != http.StatusConflict || body["error"] != "busy" || body["runId"] != "r1" {
		t.Fatalf("%d %v", resp.StatusCode, body)
	}
	if resp, _ = call(t, srv, http.MethodGet, "/run/r2", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("the refused run must not exist, got %d", resp.StatusCode)
	}
	f.release <- struct{}{}
}

func TestTerminalStateIsKeptUntilTheNextRun(t *testing.T) {
	f := newFake()
	_, srv := newTestHost(t, f)
	call(t, srv, http.MethodPost, "/run", startBody("r1"))
	awaitStarted(t, f)
	f.release <- struct{}{}
	first := awaitState(t, srv, "r1", StateCompleted)
	for i := 0; i < 3; i++ {
		_, again := call(t, srv, http.MethodGet, "/run/r1", "")
		if !jsonEqual(first, again) {
			t.Fatalf("terminal state changed: %v then %v", first, again)
		}
	}
	if resp, _ := call(t, srv, http.MethodPost, "/run", startBody("r2")); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("a new run after a terminal one must start, got %d", resp.StatusCode)
	}
	awaitStarted(t, f)
	if resp, _ := call(t, srv, http.MethodGet, "/run/r1", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("the earlier state goes at the next POST /run, got %d", resp.StatusCode)
	}
	f.release <- struct{}{}
}

func jsonEqual(a, b map[string]any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func TestTheReportIsTrimmedOnce(t *testing.T) {
	f := newFake()
	f.report = Report{Status: "succeeded", Result: strings.Repeat("r", MaxResult*2)}
	for i := 0; i < MaxTurns+50; i++ {
		f.report.Turns = append(f.report.Turns, TurnReport{Model: "m"})
	}
	_, srv := newTestHost(t, f)
	call(t, srv, http.MethodPost, "/run", startBody("r1"))
	awaitStarted(t, f)
	f.release <- struct{}{}
	report, _ := awaitState(t, srv, "r1", StateCompleted)["report"].(map[string]any)
	turns, _ := report["turns"].([]any)
	if result, _ := report["result"].(string); len(result) != MaxResult || len(turns) != MaxTurns {
		t.Fatalf("result=%d turns=%d", len(result), len(turns))
	}
}

func TestACancelEndsARunningRun(t *testing.T) {
	f := newFake()
	rec := newExitRecorder()
	_, srv := newTestHost(t, f, WithExit(rec.exit))
	call(t, srv, http.MethodPost, "/run", startBody("r1"))
	awaitStarted(t, f)

	resp, body := call(t, srv, http.MethodPost, "/run/r1/cancel", "")
	if resp.StatusCode != http.StatusAccepted || body["state"] != StateFailed || body["reason"] != ReasonCancelled {
		t.Fatalf("%d %v", resp.StatusCode, body)
	}
	select {
	case <-f.cancelled:
	case <-time.After(waitFor):
		t.Fatal("the harness never saw its context end")
	}
	final := awaitState(t, srv, "r1", StateFailed)
	if final["reason"] != ReasonCancelled || final["report"] != nil {
		t.Fatalf("%v", final)
	}
	select {
	case code := <-rec.codes:
		t.Fatalf("a harness that honoured the cancel must not end the process, exit(%d)", code)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestAHarnessThatIgnoresACancelEndsTheProcessAfterTheAnswer(t *testing.T) {
	f := newFake()
	f.honourCancel = false
	rec := newExitRecorder()
	_, srv := newTestHost(t, f, WithExit(rec.exit))
	call(t, srv, http.MethodPost, "/run", startBody("r1"))
	awaitStarted(t, f)

	resp, body := call(t, srv, http.MethodPost, "/run/r1/cancel", "")
	if resp.StatusCode != http.StatusAccepted || body["reason"] != ReasonCancelled {
		t.Fatalf("the cancel is answered before the exit: %d %v", resp.StatusCode, body)
	}
	select {
	case code := <-rec.codes:
		if code == 0 {
			t.Fatal("an unhonoured cancel exits non-zero")
		}
	case <-time.After(waitFor):
		t.Fatal("the process did not exit")
	}
	if _, body = call(t, srv, http.MethodGet, "/run/r1", ""); body["reason"] != ReasonCancelled {
		t.Fatalf("%v", body)
	}
	f.release <- struct{}{}
}

func TestACancelAfterCompletionChangesNothing(t *testing.T) {
	f := newFake()
	_, srv := newTestHost(t, f)
	call(t, srv, http.MethodPost, "/run", startBody("r1"))
	awaitStarted(t, f)
	f.release <- struct{}{}
	awaitState(t, srv, "r1", StateCompleted)

	resp, body := call(t, srv, http.MethodPost, "/run/r1/cancel", "")
	if resp.StatusCode != http.StatusOK || body["state"] != StateCompleted || body["report"] == nil {
		t.Fatalf("%d %v", resp.StatusCode, body)
	}
}

func TestACancelOfAnUnknownRunChangesNothing(t *testing.T) {
	f := newFake()
	_, srv := newTestHost(t, f)
	call(t, srv, http.MethodPost, "/run", startBody("r1"))
	awaitStarted(t, f)

	if resp, _ := call(t, srv, http.MethodPost, "/run/other/cancel", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("got %d", resp.StatusCode)
	}
	if _, body := call(t, srv, http.MethodGet, "/run/r1", ""); body["state"] != StateRunning {
		t.Fatalf("an unknown cancel must not touch the running run: %v", body)
	}
	f.release <- struct{}{}
}

func TestAHarnessErrorIsAFailedRunWithoutAReport(t *testing.T) {
	f := newFake()
	f.err = errors.New("model unreachable")
	_, srv := newTestHost(t, f)
	call(t, srv, http.MethodPost, "/run", startBody("r1"))
	awaitStarted(t, f)
	f.release <- struct{}{}
	body := awaitState(t, srv, "r1", StateFailed)
	if body["reason"] != ReasonHarnessError || body["detail"] != "model unreachable" || body["report"] != nil {
		t.Fatalf("%v", body)
	}
}

func TestReadiness(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"context usable", nil, http.StatusOK},
		{"context still restoring", errors.New("restoring"), http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake()
			f.readyErr = tc.err
			_, srv := newTestHost(t, f)
			if resp, _ := call(t, srv, http.MethodGet, "/ready", ""); resp.StatusCode != tc.want {
				t.Fatalf("got %d want %d", resp.StatusCode, tc.want)
			}
		})
	}
}

func TestShutdownStopsTheRunAndExitsZero(t *testing.T) {
	f := newFake()
	rec := newExitRecorder()
	_, srv := newTestHost(t, f, WithExit(rec.exit))
	call(t, srv, http.MethodPost, "/run", startBody("r1"))
	awaitStarted(t, f)

	if resp, _ := call(t, srv, http.MethodPost, "/shutdown", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("got %d", resp.StatusCode)
	}
	select {
	case code := <-rec.codes:
		if code != 0 {
			t.Fatalf("exit(%d)", code)
		}
	case <-time.After(waitFor):
		t.Fatal("the process did not exit")
	}
	select {
	case <-f.cancelled:
	case <-time.After(waitFor):
		t.Fatal("a running unit must be cancelled by a shutdown")
	}
}

func TestShutdownWithNoActiveRunExitsZeroAtOnce(t *testing.T) {
	f := newFake()
	rec := newExitRecorder()
	_, srv := newTestHost(t, f, WithExit(rec.exit))

	if resp, _ := call(t, srv, http.MethodPost, "/shutdown", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("got %d", resp.StatusCode)
	}
	select {
	case code := <-rec.codes:
		if code != 0 {
			t.Fatalf("exit(%d)", code)
		}
	case <-time.After(waitFor):
		t.Fatal("the process did not exit")
	}
}

func TestShutdownWaitsForAnUnresponsiveRunThenExitsZero(t *testing.T) {
	f := newFake()
	f.honourCancel = false
	rec := newExitRecorder()
	_, srv := newTestHost(t, f, WithExit(rec.exit))
	call(t, srv, http.MethodPost, "/run", startBody("r1"))
	awaitStarted(t, f)

	resp, _ := call(t, srv, http.MethodPost, "/shutdown", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the shutdown is answered before the exit: %d", resp.StatusCode)
	}
	select {
	case code := <-rec.codes:
		if code != 0 {
			t.Fatalf("a shutdown exits zero even when the run never settles, got exit(%d)", code)
		}
	case <-time.After(waitFor):
		t.Fatal("the process did not exit once the run's cancelSettle elapsed")
	}
	f.release <- struct{}{}
}

func TestRequestsTheAPIRefuses(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, body string
		want                     int
	}{
		{"malformed json", http.MethodPost, "/run", `{`, http.StatusBadRequest},
		{"no run id", http.MethodPost, "/run", `{"unit":{}}`, http.StatusBadRequest},
		{"no unit", http.MethodPost, "/run", `{"runId":"r1"}`, http.StatusBadRequest},
		{"null unit", http.MethodPost, "/run", `{"runId":"r1","unit":null}`, http.StatusBadRequest},
		{"unit not an object", http.MethodPost, "/run", `{"runId":"r1","unit":"x"}`, http.StatusBadRequest},
		{"oversized body", http.MethodPost, "/run", `{"runId":"r1","unit":{"p":"` + strings.Repeat("a", maxRunBody) + `"}}`, http.StatusBadRequest},
		{"get on run collection", http.MethodGet, "/run", "", http.StatusMethodNotAllowed},
		{"post on a status", http.MethodPost, "/run/r1", "", http.StatusMethodNotAllowed},
		{"get on cancel", http.MethodGet, "/run/r1/cancel", "", http.StatusMethodNotAllowed},
		{"post on ready", http.MethodPost, "/ready", "", http.StatusMethodNotAllowed},
		{"get on shutdown", http.MethodGet, "/shutdown", "", http.StatusMethodNotAllowed},
		{"unknown run", http.MethodGet, "/run/nope", "", http.StatusNotFound},
		{"unknown path", http.MethodGet, "/elsewhere", "", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake()
			_, srv := newTestHost(t, f)
			if resp, _ := call(t, srv, tc.method, tc.path, tc.body); resp.StatusCode != tc.want {
				t.Fatalf("got %d want %d", resp.StatusCode, tc.want)
			}
			if f.executions.Load() != 0 {
				t.Fatal("a refused request must start nothing")
			}
		})
	}
}

func TestAddrFromEnv(t *testing.T) {
	t.Setenv(addrEnv, "")
	if got := AddrFromEnv(); got != DefaultAddr || !strings.HasPrefix(got, "127.0.0.1:") {
		t.Fatalf("default must be loopback, got %q", got)
	}
	t.Setenv(addrEnv, "127.0.0.1:9999")
	if got := AddrFromEnv(); got != "127.0.0.1:9999" {
		t.Fatalf("got %q", got)
	}
}

func TestServeStopsAndCancelsTheRunWhenItsContextEnds(t *testing.T) {
	f := newFake()
	host := New(f)
	var lc net.ListenConfig
	lis, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	var serveErr error
	go func() { defer wg.Done(); serveErr = host.Serve(ctx, lis) }()

	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+lis.Addr().String()+"/run", strings.NewReader(startBody("r1")))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	awaitStarted(t, f)
	stop()
	wg.Wait()
	if serveErr != nil {
		t.Fatalf("a clean stop is not an error: %v", serveErr)
	}
	select {
	case <-f.cancelled:
	case <-time.After(waitFor):
		t.Fatal("the run must be cancelled")
	}
}

func TestServeWaitsForAnUnresponsiveRunBeforeReturning(t *testing.T) {
	f := newFake()
	f.honourCancel = false
	host := New(f, WithCancelSettle(50*time.Millisecond))
	var lc net.ListenConfig
	lis, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	var serveErr error
	go func() { defer wg.Done(); serveErr = host.Serve(ctx, lis) }()

	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+lis.Addr().String()+"/run", strings.NewReader(startBody("r1")))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	awaitStarted(t, f)

	before := time.Now()
	stop()
	wg.Wait()
	if elapsed := time.Since(before); elapsed < 50*time.Millisecond {
		t.Fatalf("Serve returned after %v, before an unresponsive run's cancelSettle elapsed", elapsed)
	}
	if serveErr != nil {
		t.Fatalf("a clean stop is not an error: %v", serveErr)
	}
	f.release <- struct{}{}
}

func TestListenAndServeNamesAnAddressItCannotBind(t *testing.T) {
	var lc net.ListenConfig
	occupied, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	err = New(newFake()).ListenAndServe(context.Background(), occupied.Addr().String())
	if err == nil || !strings.Contains(err.Error(), occupied.Addr().String()) {
		t.Fatalf("want an error naming the address, got %v", err)
	}
}

func TestTheCancelSettleDefaultIsTheSharedFiveSeconds(t *testing.T) {
	if DefaultCancelSettle != 5*time.Second {
		t.Fatalf("DefaultCancelSettle = %s, want 5s, the value the Node host shares", DefaultCancelSettle)
	}
	if got := New(newFake()).cancelSettle; got != DefaultCancelSettle {
		t.Fatalf("a host built with no option settles for %s, want %s", got, DefaultCancelSettle)
	}
}

func TestStartingARunBeforeTheHarnessIsReadyAnswers503AndStartsNothing(t *testing.T) {
	f := newFake()
	f.readyErr = errors.New("restoring context")
	_, srv := newTestHost(t, f)
	resp, body := call(t, srv, http.MethodPost, "/run", startBody("r1"))
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("got %d %v, want 503", resp.StatusCode, body)
	}
	if resp, _ := call(t, srv, http.MethodGet, "/run/r1", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a refused run left state behind: %d", resp.StatusCode)
	}
	f.readyErr = nil
	if resp, _ := call(t, srv, http.MethodPost, "/run", startBody("r1")); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("once ready, got %d, want 202", resp.StatusCode)
	}
	awaitStarted(t, f)
	f.release <- struct{}{}
}

func TestTheRunAPIIsServedOnLoopbackOnly(t *testing.T) {
	for _, tc := range []struct {
		addr, want string
		ok         bool
	}{
		{"127.0.0.1:8090", "127.0.0.1:8090", true},
		{"localhost:8090", "localhost:8090", true},
		{"[::1]:8090", "[::1]:8090", true},
		{":8090", "127.0.0.1:8090", true},
		{"0.0.0.0:8090", "", false},
		{"192.0.2.3:8090", "", false},
		{"example.com:8090", "", false},
		{"8090", "", false},
	} {
		got, err := loopbackAddr(tc.addr)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("loopbackAddr(%q) = %q, %v; want %q ok=%v", tc.addr, got, err, tc.want, tc.ok)
		}
	}
	if err := New(newFake()).ListenAndServe(context.Background(), "0.0.0.0:0"); err == nil {
		t.Fatal("ListenAndServe on a wildcard address must refuse")
	}
}
