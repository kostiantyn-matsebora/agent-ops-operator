//go:build system

package system

// Section 6 (runtime-trace, task 6.2) — a REAL AgentRuntime
// (runtimes/claude, section 11's own real-runtime lane, agent_test.go), not
// test/stubruntime, so the trace events a subscriber receives genuinely
// originate from a real model's own streaming output (trace.js posting
// what the SDK's own `assistant` message content actually carried) rather
// than a synthesized fixture.
//
// The full browser-driven path — a real React conversation view rendering
// thinking/tool cards for a person to look at — is OUT OF SCOPE for this
// sandbox: there is no real browser driving a live conversation here
// (docs/testing.md's e2e-live suite runs Playwright against the frontend,
// which this sandbox cannot add a credentialed real-model run to without
// touching platform/console/, explicitly out of bounds for this task). What
// IS proved here, at the wire level, is the fact only a real model run
// decides: that GET /channel/trace/stream's own events match what THIS
// run's own tool call and answer actually were — a real tool name, and the
// real pod name the run's own completion report also names, not a
// hand-written string this test invented.
//
// FULL TIER, and SKIPPED without the credential — requireAgent (agent_test.go)
// checks CLAUDE_CODE_OAUTH_TOKEN, which the environment carries under
// AGENTOPS_REAL_MODEL_TOKEN in a cloud session (gotchas.md); the invocation
// maps it for this test PROCESS alone:
//
//	CLAUDE_CODE_OAUTH_TOKEN="${AGENTOPS_REAL_MODEL_TOKEN:-$CLAUDE_CODE_OAUTH_TOKEN}" \
//	  go test -tags system -run TestTraceStreamCarriesTheRealModelsOwnToolUseAndAnswer ./test/system/

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

func TestTraceStreamCarriesTheRealModelsOwnToolUseAndAnswer(t *testing.T) {
	e := requireAgent(t)
	setupAgent(t, e)
	ctx := context.Background()

	// A fact this test did NOT hand the model: the real manager pod's own
	// generated name. The model can only name it by actually invoking its
	// bound Kubernetes read tool against the real cluster.
	pods, err := e.K.Pods(ctx, "app.kubernetes.io/name=agentops-manager")
	if err != nil || len(pods) == 0 {
		t.Fatalf("listing the manager's own pod: %v (%d found)", err, len(pods))
	}
	wantPod := pods[0].Name

	// Subscribed BEFORE the task is even posted — the hub replays nothing
	// (design D4), and a real model call's own latency (seconds, at least)
	// leaves no realistic race against opening one HTTP connection first.
	sctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	resp := openTraceStream(sctx, t, e.Manager.URL(), bearerPrefix+e.Values.AdapterToken)
	defer resp.Body.Close()
	frames := streamFrames(resp)

	fp := "e2e-agent-trace-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	e.PostTask(t, agentSource, fp,
		"Using your Kubernetes read tools, reply with only the name of the pod in namespace "+Namespace+" whose name starts with agentops-manager.")
	conv := e.ConversationFor(t, fp, 2*time.Minute)
	t.Cleanup(func() {
		_ = e.K.Delete(context.Background(), &agentopsv1alpha1.Conversation{ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: conv.Name}})
	})

	conv = e.WaitRun(t, conv.Name, 1, 10*time.Minute)
	run := conv.Status.Runs[0]
	if run.Status != "succeeded" || !strings.Contains(run.Result, wantPod) {
		t.Fatalf("the real run must succeed and NAME the real pod in its own completion report: %+v", run)
	}

	assertRealTraceNamesTheToolAndThePod(t, frames, wantPod)
}

// assertRealTraceNamesTheToolAndThePod drains whatever the hub already
// delivered (the run is finished, so nothing more will arrive) and fails
// unless a REAL tool.start/tool.end pair and the real pod name are both
// present — a fixture could invent a tool name, but not the live cluster's
// own generated pod suffix this test read independently above.
func assertRealTraceNamesTheToolAndThePod(t *testing.T, frames <-chan string, wantPod string) {
	t.Helper()
	var sawToolStart, sawToolOutputNamesThePod, sawTextNamesThePod bool
	// The run already finished; this only drains the subscriber's own
	// channel of whatever the hub already queued for it, so a short bound
	// is a drain timeout, never a wait for new agent output.
	deadline := time.After(20 * time.Second)
	for !sawToolStart || !sawToolOutputNamesThePod {
		select {
		case f, ok := <-frames:
			if !ok {
				t.Fatalf("the trace stream ended early: toolStart=%v toolOutput=%v text=%v", sawToolStart, sawToolOutputNamesThePod, sawTextNamesThePod)
			}
			if !strings.HasPrefix(f, "trace ") {
				continue
			}
			switch {
			case strings.Contains(f, `"kind":"tool.start"`):
				sawToolStart = true
			case strings.Contains(f, `"kind":"tool.end"`) && strings.Contains(f, wantPod):
				sawToolOutputNamesThePod = true
			case strings.Contains(f, `"kind":"text"`) && strings.Contains(f, wantPod):
				sawTextNamesThePod = true
			}
		case <-deadline:
			t.Fatalf("the real model's own tool.start/tool.end trace never arrived: toolStart=%v toolOutput=%v text=%v",
				sawToolStart, sawToolOutputNamesThePod, sawTextNamesThePod)
		}
	}
	// The final answer echoing the pod name as TEXT is the model's own
	// phrasing choice (RT-7: omitted, never synthesized, when the vendor
	// does not produce one for this turn) — recorded, not required, same
	// posture design D11 takes for `thinking` being adaptive-by-default.
	t.Logf("text trace event also named the pod: %v", sawTextNamesThePod)
}
