//go:build conformance

package conformance

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// Pod is what a conversation's runtime pod is made of since the run API
// (design conversation-inputs-on-convoy-queues, D12): the REAL input-consumer
// binary, built from platform/input-consumer, in front of one harness. The
// consumer claims, renews, times out and reports against FakeManager; the
// harness serves the run API on loopback and never talks to the manager.
type Pod struct {
	Harness  *Process
	Consumer *Process
}

// startPod starts the harness with startHarness, then the input-consumer. Both
// get the same environment, as the pod's two containers each get their share of
// it: the consumer reads CONTROL_URL, CONVO_ID, POD_NAME, RUN_API_ADDR,
// RUN_TIMEOUT_MS and RUNTIME_IDLE_TTL_M, the harness reads the rest.
func startPod(t *testing.T, startHarness func(env []string) *Process, env []string) *Pod {
	t.Helper()
	env = append(append([]string{}, env...), fmt.Sprintf("RUN_API_ADDR=127.0.0.1:%d", freePort(t)))
	harness := startHarness(env)
	consumer := start(t, "input-consumer", build(t, "platform/input-consumer"), env)
	return &Pod{Harness: harness, Consumer: consumer}
}

// startBinaryPod is a pod whose harness is a Go binary of the repository.
func startBinaryPod(t *testing.T, name, dir string, env []string) *Pod {
	t.Helper()
	bin := build(t, dir)
	return startPod(t, func(env []string) *Process { return start(t, name, bin, env) }, env)
}

// startOllamaPod is a pod on the real runtimes/ollama binary.
func startOllamaPod(t *testing.T, env []string) *Pod {
	t.Helper()
	return startBinaryPod(t, "runtime-ollama", "runtimes/ollama", env)
}

// startPiPod is a pod on the real runtimes/pi.
func startPiPod(t *testing.T, env []string) *Pod {
	t.Helper()
	return startPod(t, func(env []string) *Process { return startPiRuntime(t, env) }, env)
}

// Exited reports whether the whole pod has ended: a pod ends only when every
// container has.
func (p *Pod) Exited() bool { return p.Harness.Exited() && p.Consumer.Exited() }

// Output is what both containers wrote, the consumer's first.
func (p *Pod) Output() string {
	return "---- input-consumer ----\n" + p.Consumer.Output() + "---- harness ----\n" + p.Harness.Output()
}

// httpGet is GET url with a context and a short timeout, for the suite's own
// probes of a server it started.
func httpGet(t *testing.T, url string) (*http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build GET %s: %w", url, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}
	return resp, nil
}
