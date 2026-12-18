//go:build conformance

package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The run API conformance suite (openspec specs/runtime-host, design D12).
//
// ONE black-box set of checks, taking nothing but the base URL of a runtime
// container, and run IDENTICALLY against both implementations of the
// runtime-host library: the Node one (runtimes/host/node, behind a tiny stub
// harness, testdata/nodestub.js) and the Go one (runtimes/host/go, behind the
// test stub runtime, test/stubruntime). Each check starts a fresh host, since a
// host keeps its latest run until the next one. A third party implementing the
// run API reads this file as the checklist:
//
//	RA-1   POST /run answers 202 with a Location and a Retry-After; the run reads running, then completed with its report
//	RA-2   the same run id again reattaches: 202, same Location, nothing started twice
//	RA-3   a different run id while one runs is 409 and names the running run id
//	RA-4   a terminal state is kept, completed or failed, until the next POST /run replaces it
//	RA-5   a report over the published bounds is trimmed once, by the host
//	RA-6   a cancel answers 202 and the run reads failed with the reason cancelled, no report
//	RA-7   a cancel of a completed run answers 200 and changes nothing
//	RA-8   a cancel of an UNKNOWN run id is 404 and changes nothing
//	RA-9   a harness that ignores a cancel ends the process, after the cancel settle (5 s by default)
//	RA-10  POST /run before the harness is ready is 503 and starts nothing; GET /ready is 503 until then
//	RA-11  POST /shutdown answers 200 and the process exits 0
//	RA-12  a harness that rejects fails the run with the reason harness-error and a detail, no report
//	RA-13  a malformed request is 400; an unknown path is 404; a wrong method is 405
//	RA-14  GET /run of an unknown run id is 404
//	RA-15  an address that is not loopback is refused at start

// runAPIDefaultSettle is the cancel settle every implementation shares.
const runAPIDefaultSettle = 5 * time.Second

// runAPIHost is one running implementation of the run API.
type runAPIHost struct {
	base string
	proc *Process
}

// runAPIOptions are the knobs a check turns, as environment of the stub
// harnesses. Both stubs read the same two.
type runAPIOptions struct {
	readyDelay   string // STUB_READY_DELAY, "<n>ms" or "<n>s"
	cancelSettle string // STUB_CANCEL_SETTLE, "<n>ms" or "<n>s"
	addr         string // RUN_API_ADDR, a free loopback port when empty
}

type runAPIImpl struct {
	name  string
	start func(t *testing.T, env []string) *Process
}

func runAPIImpls() []runAPIImpl {
	return []runAPIImpl{
		{"node", func(t *testing.T, env []string) *Process {
			t.Helper()
			script := filepath.Join(repoRoot(), "platform", "manager", "test", "conformance", "testdata", "nodestub.js")
			nodeBin, err := exec.LookPath("node")
			if err != nil {
				t.Fatalf("node not found on PATH: %v", err)
			}
			return startCommand(t, "runapi-node", exec.CommandContext(context.Background(), nodeBin, script), env)
		}},
		{"go", func(t *testing.T, env []string) *Process {
			t.Helper()
			return start(t, "runapi-go", build(t, "test/stubruntime"), env)
		}},
	}
}

// startCommand is start() for a command that is not a bare binary.
func startCommand(t *testing.T, name string, cmd *exec.Cmd, env []string) *Process {
	t.Helper()
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}, env...)
	buf := &lockedBuffer{}
	cmd.Stdout, cmd.Stderr = buf, buf
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting %s: %v", name, err)
	}
	p := &Process{Name: name, cmd: cmd, out: buf, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(p.done) }()
	t.Cleanup(func() {
		p.Stop()
		if t.Failed() {
			t.Logf("---- %s output ----\n%s", name, buf.String())
		}
	})
	return p
}

// launch starts the implementation and waits until it answers on its port.
func (impl runAPIImpl) launch(t *testing.T, o runAPIOptions) *runAPIHost {
	t.Helper()
	addr := o.addr
	if addr == "" {
		addr = fmt.Sprintf("127.0.0.1:%d", freePort(t))
	}
	env := []string{"RUN_API_ADDR=" + addr, "WORKSPACE=" + t.TempDir()}
	if o.readyDelay != "" {
		env = append(env, "STUB_READY_DELAY="+o.readyDelay)
	}
	if o.cancelSettle != "" {
		env = append(env, "STUB_CANCEL_SETTLE="+o.cancelSettle)
	}
	h := &runAPIHost{base: "http://" + addr, proc: impl.start(t, env)}
	waitFor(t, impl.name+" to answer", 15*time.Second, func() bool {
		resp, err := httpGet(t, h.base+"/ready")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return true
	})
	return h
}

// reply is one answer: status, headers and the body decoded as a JSON object.
type reply struct {
	status int
	header http.Header
	body   map[string]any
	raw    string
}

func (h *runAPIHost) call(t *testing.T, method, path string, body any) reply {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, h.base+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	r := reply{status: resp.StatusCode, header: resp.Header, raw: string(raw)}
	_ = json.Unmarshal(raw, &r.body)
	return r
}

// run is POST /run with a unit that plays task.
func (h *runAPIHost) run(t *testing.T, id, task string) reply {
	t.Helper()
	return h.call(t, http.MethodPost, "/run", map[string]any{
		"runId": id, "unit": map[string]any{"runId": id, "convo": "ra", "promptVars": map[string]string{"USER_TASK": task}},
	})
}

func (h *runAPIHost) status(t *testing.T, id string) reply {
	t.Helper()
	return h.call(t, http.MethodGet, "/run/"+id, nil)
}

// await polls GET /run/{id} until the state is want.
func (h *runAPIHost) await(t *testing.T, id, want string) reply {
	t.Helper()
	var last reply
	waitFor(t, "run "+id+" to read "+want, 15*time.Second, func() bool {
		last = h.status(t, id)
		return last.status == http.StatusOK && last.body["state"] == want
	})
	return last
}

// forEachImpl runs check against a fresh host of each implementation.
func forEachImpl(t *testing.T, o runAPIOptions, check func(t *testing.T, h *runAPIHost)) {
	t.Helper()
	for _, impl := range runAPIImpls() {
		t.Run(impl.name, func(t *testing.T) {
			t.Parallel()
			check(t, impl.launch(t, o))
		})
	}
}

func expect(t *testing.T, what string, r reply, status int) {
	t.Helper()
	if r.status != status {
		t.Fatalf("%s: got %d %s, want %d", what, r.status, r.raw, status)
	}
}

func expectField(t *testing.T, what string, r reply, key string, want any) {
	t.Helper()
	if r.body[key] != want {
		t.Fatalf("%s: %s = %v, want %v in %s", what, key, r.body[key], want, r.raw)
	}
}

func TestRunAPI1ARunIsStartedAndRead(t *testing.T) {
	t.Parallel()
	forEachImpl(t, runAPIOptions{}, func(t *testing.T, h *runAPIHost) {
		t.Helper()
		started := h.run(t, "r1", "hold 30")
		expect(t, "POST /run", started, http.StatusAccepted)
		if started.header.Get("Location") != "/run/r1" {
			t.Fatalf("Location = %q, want /run/r1", started.header.Get("Location"))
		}
		if n, err := strconv.Atoi(started.header.Get("Retry-After")); err != nil || n < 1 {
			t.Fatalf("Retry-After = %q, want whole seconds of at least 1", started.header.Get("Retry-After"))
		}
		expectField(t, "POST /run", started, "state", "running")
		running := h.status(t, "r1")
		expect(t, "GET /run while running", running, http.StatusOK)
		expectField(t, "GET /run while running", running, "state", "running")
		if running.header.Get("Retry-After") == "" {
			t.Fatal("a running run must carry a Retry-After")
		}

		h.call(t, http.MethodPost, "/run/r1/cancel", nil)
		expect(t, "second run after the first ended", h.run(t, "r2", "echo hi"), http.StatusAccepted)
		done := h.await(t, "r2", "completed")
		report, _ := done.body["report"].(map[string]any)
		if report["status"] != "succeeded" || report["result"] != "[stub] hi" {
			t.Fatalf("the completed run must carry the harness's report: %s", done.raw)
		}
		if done.header.Get("Retry-After") != "" {
			t.Fatal("a terminal run needs no Retry-After")
		}
	})
}

func TestRunAPI2TheSameRunIDReattaches(t *testing.T) {
	t.Parallel()
	forEachImpl(t, runAPIOptions{}, func(t *testing.T, h *runAPIHost) {
		t.Helper()
		first := h.run(t, "r1", "hold 30")
		again := h.run(t, "r1", "hold 30")
		expect(t, "the first POST /run", first, http.StatusAccepted)
		expect(t, "the repeated POST /run", again, http.StatusAccepted)
		if again.header.Get("Location") != first.header.Get("Location") {
			t.Fatalf("a reattach must name the same Location: %q then %q", first.header.Get("Location"), again.header.Get("Location"))
		}
		time.Sleep(200 * time.Millisecond)
		if n := strings.Count(h.proc.Output(), "run r1 directive=hold"); n != 1 {
			t.Fatalf("the harness must be started once for one run id, got %d:\n%s", n, h.proc.Output())
		}
	})
}

func TestRunAPI3ASecondConcurrentRunIsRefused(t *testing.T) {
	t.Parallel()
	forEachImpl(t, runAPIOptions{}, func(t *testing.T, h *runAPIHost) {
		t.Helper()
		h.run(t, "r1", "hold 30")
		other := h.run(t, "r2", "echo hi")
		expect(t, "a different run id while one runs", other, http.StatusConflict)
		expectField(t, "the refusal", other, "runId", "r1")
		expectField(t, "the refusal", other, "error", "busy")
		expectField(t, "the run that was running", h.status(t, "r1"), "state", "running")
		expect(t, "the refused run", h.status(t, "r2"), http.StatusNotFound)
	})
}

func TestRunAPI4ATerminalStateIsKeptUntilTheNextRun(t *testing.T) {
	t.Parallel()
	forEachImpl(t, runAPIOptions{}, func(t *testing.T, h *runAPIHost) {
		t.Helper()
		h.run(t, "ok", "echo kept")
		first := h.await(t, "ok", "completed")
		for i := 0; i < 3; i++ {
			again := h.status(t, "ok")
			if again.raw != first.raw {
				t.Fatalf("a completed run must keep answering the same: %s then %s", first.raw, again.raw)
			}
		}
		expect(t, "the next run", h.run(t, "bad", "harness-error"), http.StatusAccepted)
		failed := h.await(t, "bad", "failed")
		if again := h.status(t, "bad"); again.raw != failed.raw {
			t.Fatalf("a failed run must keep answering the same: %s then %s", failed.raw, again.raw)
		}
		expect(t, "the replaced run", h.status(t, "ok"), http.StatusNotFound)
	})
}

func TestRunAPI5TheReportIsTrimmedOnce(t *testing.T) {
	t.Parallel()
	forEachImpl(t, runAPIOptions{}, func(t *testing.T, h *runAPIHost) {
		t.Helper()
		h.run(t, "big", "big-report")
		report, _ := h.await(t, "big", "completed").body["report"].(map[string]any)
		result, _ := report["result"].(string)
		turns, _ := report["turns"].([]any)
		if result == "" || len(result) > 2000 || len(turns) == 0 || len(turns) > 200 {
			t.Fatalf("the report must be cut to the published bounds, got result %d bytes and %d turns", len(result), len(turns))
		}
	})
}

func TestRunAPI6ACancelEndsTheRun(t *testing.T) {
	t.Parallel()
	forEachImpl(t, runAPIOptions{}, func(t *testing.T, h *runAPIHost) {
		t.Helper()
		h.run(t, "r1", "hold 30")
		cancelled := h.call(t, http.MethodPost, "/run/r1/cancel", nil)
		expect(t, "POST /run/r1/cancel", cancelled, http.StatusAccepted)
		expectField(t, "the cancel answer", cancelled, "state", "failed")
		expectField(t, "the cancel answer", cancelled, "reason", "cancelled")
		got := h.status(t, "r1")
		expectField(t, "the status after a cancel", got, "state", "failed")
		expectField(t, "the status after a cancel", got, "reason", "cancelled")
		if _, has := got.body["report"]; has {
			t.Fatalf("a cancelled run has no report: %s", got.raw)
		}
		time.Sleep(300 * time.Millisecond)
		if h.proc.Exited() {
			t.Fatalf("a harness that honours the cancel keeps the process alive:\n%s", h.proc.Output())
		}
		expectField(t, "the status, a moment later", h.status(t, "r1"), "reason", "cancelled")
	})
}

func TestRunAPI7ACancelAfterCompletionChangesNothing(t *testing.T) {
	t.Parallel()
	forEachImpl(t, runAPIOptions{}, func(t *testing.T, h *runAPIHost) {
		t.Helper()
		h.run(t, "r1", "echo hi")
		done := h.await(t, "r1", "completed")
		late := h.call(t, http.MethodPost, "/run/r1/cancel", nil)
		expect(t, "a cancel of a completed run", late, http.StatusOK)
		expectField(t, "a cancel of a completed run", late, "state", "completed")
		if after := h.status(t, "r1"); after.raw != done.raw {
			t.Fatalf("a late cancel changed the run: %s then %s", done.raw, after.raw)
		}
	})
}

func TestRunAPI8ACancelOfAnUnknownRunIs404(t *testing.T) {
	t.Parallel()
	forEachImpl(t, runAPIOptions{}, func(t *testing.T, h *runAPIHost) {
		t.Helper()
		h.run(t, "r1", "hold 30")
		expect(t, "a cancel of an unknown run id", h.call(t, http.MethodPost, "/run/nope/cancel", nil), http.StatusNotFound)
		expectField(t, "the run that is running", h.status(t, "r1"), "state", "running")
	})
}

func TestRunAPI9AHarnessThatIgnoresACancelEndsTheProcess(t *testing.T) {
	t.Parallel()
	forEachImpl(t, runAPIOptions{cancelSettle: "300ms"}, func(t *testing.T, h *runAPIHost) {
		t.Helper()
		h.run(t, "r1", "ignore-cancel")
		cancelled := h.call(t, http.MethodPost, "/run/r1/cancel", nil)
		expect(t, "the cancel is answered before the process goes", cancelled, http.StatusAccepted)
		expectField(t, "the cancel answer", cancelled, "reason", "cancelled")
		waitFor(t, "the process to exit", 10*time.Second, h.proc.Exited)
		if code := h.proc.ExitCode(); code == 0 {
			t.Fatalf("a process ended by an ignored cancel exits non-zero, got %d", code)
		}
	})
}

func TestRunAPI9TheDefaultCancelSettleIsFiveSeconds(t *testing.T) {
	t.Parallel()
	forEachImpl(t, runAPIOptions{}, func(t *testing.T, h *runAPIHost) {
		t.Helper()
		h.run(t, "r1", "ignore-cancel")
		cancelledAt := time.Now()
		expect(t, "the cancel", h.call(t, http.MethodPost, "/run/r1/cancel", nil), http.StatusAccepted)
		time.Sleep(runAPIDefaultSettle - time.Second)
		if h.proc.Exited() {
			t.Fatalf("the process went %s after the cancel, before the %s settle", time.Since(cancelledAt), runAPIDefaultSettle)
		}
		waitFor(t, "the process to exit after the settle", 5*time.Second, h.proc.Exited)
		if waited := time.Since(cancelledAt); waited < runAPIDefaultSettle-200*time.Millisecond {
			t.Fatalf("the process exited %s after the cancel, want about %s", waited, runAPIDefaultSettle)
		}
	})
}

func TestRunAPI10ARunBeforeReadinessIsRefused(t *testing.T) {
	t.Parallel()
	forEachImpl(t, runAPIOptions{readyDelay: "2s"}, func(t *testing.T, h *runAPIHost) {
		t.Helper()
		expect(t, "GET /ready before the context is usable", h.call(t, http.MethodGet, "/ready", nil), http.StatusServiceUnavailable)
		expect(t, "POST /run before the harness is ready", h.run(t, "r1", "echo hi"), http.StatusServiceUnavailable)
		expect(t, "the refused run left no state", h.status(t, "r1"), http.StatusNotFound)
		waitFor(t, "readiness", 10*time.Second, func() bool {
			return h.call(t, http.MethodGet, "/ready", nil).status == http.StatusOK
		})
		expect(t, "POST /run once ready", h.run(t, "r1", "echo hi"), http.StatusAccepted)
		h.await(t, "r1", "completed")
	})
}

func TestRunAPI11ShutdownExitsZero(t *testing.T) {
	t.Parallel()
	forEachImpl(t, runAPIOptions{}, func(t *testing.T, h *runAPIHost) {
		t.Helper()
		expect(t, "POST /shutdown", h.call(t, http.MethodPost, "/shutdown", nil), http.StatusOK)
		waitFor(t, "the process to exit", 10*time.Second, h.proc.Exited)
		if code := h.proc.ExitCode(); code != 0 {
			t.Fatalf("POST /shutdown must exit 0, got %d:\n%s", code, h.proc.Output())
		}
	})
}

func TestRunAPI12AHarnessRejectionFailsTheRunWithHarnessError(t *testing.T) {
	t.Parallel()
	forEachImpl(t, runAPIOptions{}, func(t *testing.T, h *runAPIHost) {
		t.Helper()
		h.run(t, "r1", "harness-error")
		failed := h.await(t, "r1", "failed")
		expectField(t, "a harness rejection", failed, "reason", "harness-error")
		if detail, _ := failed.body["detail"].(string); !strings.Contains(detail, "scripted harness error") {
			t.Fatalf("the failure must carry the harness's own detail: %s", failed.raw)
		}
		if _, has := failed.body["report"]; has {
			t.Fatalf("a failed run has no report: %s", failed.raw)
		}
	})
}

func TestRunAPI13AMalformedRequestIsRefused(t *testing.T) {
	t.Parallel()
	forEachImpl(t, runAPIOptions{}, func(t *testing.T, h *runAPIHost) {
		t.Helper()
		for name, body := range map[string]any{
			"not JSON":             "{",
			"no run id":            map[string]any{"unit": map[string]any{}},
			"an empty run id":      map[string]any{"runId": "", "unit": map[string]any{}},
			"no unit":              map[string]any{"runId": "r1"},
			"a unit not an object": map[string]any{"runId": "r1", "unit": []any{}},
		} {
			expect(t, "POST /run with "+name, h.call(t, http.MethodPost, "/run", body), http.StatusBadRequest)
		}
		expect(t, "an unknown path", h.call(t, http.MethodGet, "/elsewhere", nil), http.StatusNotFound)
		for _, c := range []struct{ method, path string }{
			{http.MethodGet, "/run"}, {http.MethodPost, "/ready"}, {http.MethodGet, "/shutdown"},
			{http.MethodPost, "/run/r1"}, {http.MethodGet, "/run/r1/cancel"},
		} {
			expect(t, c.method+" "+c.path, h.call(t, c.method, c.path, nil), http.StatusMethodNotAllowed)
		}
	})
}

func TestRunAPI14AnUnknownRunIDIs404(t *testing.T) {
	t.Parallel()
	forEachImpl(t, runAPIOptions{}, func(t *testing.T, h *runAPIHost) {
		t.Helper()
		expect(t, "GET /run of an unknown id", h.status(t, "never-started"), http.StatusNotFound)
	})
}

func TestRunAPI15ANonLoopbackAddressIsRefused(t *testing.T) {
	t.Parallel()
	for _, impl := range runAPIImpls() {
		t.Run(impl.name, func(t *testing.T) {
			t.Parallel()
			port := freePort(t)
			p := impl.start(t, []string{fmt.Sprintf("RUN_API_ADDR=0.0.0.0:%d", port), "WORKSPACE=" + t.TempDir()})
			waitFor(t, "the process to refuse the address and exit", 10*time.Second, p.Exited)
			if p.ExitCode() == 0 || !strings.Contains(p.Output(), "loopback") {
				t.Fatalf("a non-loopback run API address must fail the start naming loopback, exit %d:\n%s", p.ExitCode(), p.Output())
			}
		})
	}
}
