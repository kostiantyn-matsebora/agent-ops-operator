//go:build system

package system

// Section 6 (runtime-trace, task 6.3) — MEASUREMENT, not a new permanently
// pinned pass/fail bound (design.md's own Risks: "[Volume on the manager]
// -> batching, bounds and drop-on-full. Measured before release."). The
// three per-field/batch NUMBERS are already pinned as REFUSALS at the unit
// tier (task 2.1's own handler tests); what only this tier can show is that
// those same ceilings still hold, and cost nothing alarming, against the
// REAL deployed manager with FIVE conversations genuinely inflight and
// tracing AT THE SAME TIME — never one lane at a time.
//
// The numbers this lane reports (manager memory before/peak/after, total
// trace bytes a single subscriber actually received) are LOGGED for a
// human to read, exactly as the task asks — "report the numbers you
// observed" — rather than asserted against a tight threshold that would
// start failing on ordinary GC noise between two kubelet samples. The one
// hard assertion left is the CONTRACT itself: a batch sized exactly AT the
// D8 per-field ceiling is accepted, and one one byte PAST it is refused —
// proven under the same five-way concurrency the memory/volume numbers are
// measured under, not in isolation.
//
// FULL TIER (the cost of five concurrent stub pods plus a kubelet stats
// read), reusing whatever replica count and NetworkPolicy state the
// install already has — this lane changes neither.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// The D8 bounds (design.md), re-stated here rather than imported: this file
// is deliberately a SYSTEM-tier client of the wire contract, same posture as
// test/stubruntime's own re-declared wire shape (structure.md: a contract
// client never imports the wire types it speaks).
const (
	traceMaxBatchBytesD8     = 256 << 10
	traceMaxArgumentsBytesD8 = 8 << 10
	traceMaxOutputBytesD8    = 32 << 10
	traceConcurrentLanes     = 5
)

func TestTraceVolumeAndManagerMemoryUnderFiveConcurrentRuns(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()

	baseline, err := managerWorkingSetBytes(ctx, e)
	if err != nil {
		t.Fatalf("reading the manager's own baseline memory: %v", err)
	}

	// Subscribed BEFORE any lane starts — one subscriber sees every one of
	// the five (console's ChannelAdapter carries stateAccess: true, D5).
	sctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	resp := openTraceStream(sctx, t, e.Manager.URL(), bearerPrefix+e.Values.AdapterToken)
	defer resp.Body.Close()
	frames := streamFrames(resp)

	stamp := strconv.FormatInt(time.Now().UnixNano(), 10)
	convNames := make([]string, traceConcurrentLanes)
	for i := 0; i < traceConcurrentLanes; i++ {
		srcName := fmt.Sprintf("e2e-trace-vol-%s-%d", stamp, i)
		mustCreate(t, e.K, source(srcName, "e2e", nil))
		p := pipeline(fmt.Sprintf("e2e-trace-vol-%s-%d", stamp, i), ProfileStub, []string{srcName}, []string{ChannelConsole})
		mustCreate(t, e.K, p)
		if readyErr := waitPipelineReady(ctx, e.K, p.Name, 2*time.Minute); readyErr != nil {
			t.Fatal(readyErr)
		}
		fp := fmt.Sprintf("e2e-trace-vol-run-%s-%d", stamp, i)
		// Held well past this whole test's own work below — the five lanes'
		// own concurrency window, not an idle wait.
		e.PostTask(t, srcName, fp, "hold 25")
		conv := e.ConversationFor(t, fp, time.Minute)
		convNames[i] = conv.Name
	}
	t.Cleanup(func() {
		for _, name := range convNames {
			_ = e.K.Delete(context.Background(), &agentopsv1alpha1.Conversation{ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: name}})
		}
	})

	// Confirm the concurrency this lane claims: all five genuinely inflight
	// AT THE SAME TIME, not five lanes that happened to run one after another.
	convIDs := make([]string, traceConcurrentLanes)
	runIDs := make([]string, traceConcurrentLanes)
	for i, name := range convNames {
		convIDs[i], runIDs[i] = waitInflightRun(ctx, t, e, name, 30*time.Second)
	}

	var peak int64
	var volumeBytesSent int
	for i := range convNames {
		code, sent := postMaxSizeTraceBatch(t, e, convIDs[i], runIDs[i], fmt.Sprintf("vol-%d", i))
		if code != 200 {
			t.Fatalf("lane %d: a batch AT the D8 per-field ceiling must be accepted while %d OTHER runs trace concurrently, got %d",
				i, traceConcurrentLanes-1, code)
		}
		volumeBytesSent += sent

		if mem, memErr := managerWorkingSetBytes(ctx, e); memErr == nil && mem > peak {
			peak = mem
		}
	}

	// One byte PAST the output ceiling, on a run still genuinely inflight
	// among the other four — refused, not silently accepted or trimmed
	// (API-14), proven under the same concurrency as the acceptance above.
	if code := postOversizeOutputTraceBatch(t, e, convIDs[0], runIDs[0]); code != 400 {
		t.Fatalf("a tool.end event one byte past the %d-byte output ceiling must be refused even under concurrent load, got %d",
			traceMaxOutputBytesD8, code)
	}

	receivedBytes, receivedEvents := drainTraceVolume(frames, 15*time.Second)

	after, err := managerWorkingSetBytes(ctx, e)
	if err != nil {
		t.Fatalf("reading the manager's own post-load memory: %v", err)
	}

	t.Logf("manager working-set memory: before=%d peak=%d after=%d bytes, across %d concurrent traced runs",
		baseline, peak, after, traceConcurrentLanes)
	t.Logf("trace volume: %d max-size batches accepted (%d bytes sent), one subscriber received %d bytes across %d events",
		traceConcurrentLanes, volumeBytesSent, receivedBytes, receivedEvents)

	// A SOFT ceiling, not a tight one: this only catches an unbounded
	// blow-up — the hub's own drop-on-full QueueSize (tracehub.go) failing
	// to cap anything — never ordinary GC noise between two kubelet samples
	// a few seconds apart.
	const saneCeiling = 512 << 20 // 512MiB
	if peak > saneCeiling {
		t.Fatalf("manager memory grew past a sane ceiling under %d concurrent traced runs: peak=%d bytes", traceConcurrentLanes, peak)
	}
}

// waitInflightRun waits for name's conversation to carry an inflight run
// (coordinator_test.go's own pattern for reading one) and returns its
// conversation ID (terminology.md: the system identity, metadata.uid on
// this backend — the SAME string every real runtime pod's own CONVO_ID
// carries) and its current run's id.
func waitInflightRun(ctx context.Context, t *testing.T, e *Env, name string, timeout time.Duration) (convID, runID string) {
	t.Helper()
	waitFor(t, "an inflight run on "+name, timeout, func() (bool, error) {
		c, err := e.K.Conversation(ctx, name)
		if err != nil || c.Status.Inflight == nil {
			return false, err
		}
		convID, runID = string(c.UID), c.Status.Inflight.RunID
		return true, nil
	})
	return convID, runID
}

// postMaxSizeTraceBatch posts a batch of five tool.end events, each with
// arguments/output sized EXACTLY at the D8 per-field ceiling — accepted,
// never refused, and sized (five events, not six-plus) to stay safely under
// the batch ceiling too so this call alone never confounds the per-field
// assertion with the batch-total one.
func postMaxSizeTraceBatch(t *testing.T, e *Env, convID, runID, marker string) (code, bytesSent int) {
	t.Helper()
	const events = 5
	args := strings.Repeat("a", traceMaxArgumentsBytesD8)
	output := strings.Repeat("b", traceMaxOutputBytesD8)
	evs := make([]map[string]any, 0, events)
	for i := 0; i < events; i++ {
		evs = append(evs, map[string]any{
			"convo": convID, "runId": runID, "seq": i + 1, "kind": "tool.end",
			"toolCallId": fmt.Sprintf("%s-%d", marker, i), "arguments": args, "output": output,
		})
	}
	body, _ := json.Marshal(map[string]any{"events": evs})
	if len(body) >= traceMaxBatchBytesD8 {
		t.Fatalf("this helper's own batch must stay under the %d-byte ceiling to isolate the per-field assertion, got %d", traceMaxBatchBytesD8, len(body))
	}
	c, out := e.do(t, "POST", e.Manager.URL()+"/work/trace", body, "")
	if c != 200 {
		t.Logf("max-size batch response: %d %s", c, out)
	}
	return c, len(body)
}

// postOversizeOutputTraceBatch posts one tool.end event whose output is one
// byte past MaxTraceOutputBytes.
func postOversizeOutputTraceBatch(t *testing.T, e *Env, convID, runID string) int {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"events": []map[string]any{{
		"convo": convID, "runId": runID, "seq": 999, "kind": "tool.end",
		"toolCallId": "oversize", "output": strings.Repeat("c", traceMaxOutputBytesD8+1),
	}}})
	code, _ := e.do(t, "POST", e.Manager.URL()+"/work/trace", body, "")
	return code
}

// drainTraceVolume reads whatever a subscriber already has buffered for up
// to window, summing the raw frame bytes and counting trace events — never
// waiting for NEW agent output, since every lane's own load already ran
// before this is called.
func drainTraceVolume(frames <-chan string, window time.Duration) (bytes, events int) {
	deadline := time.After(window)
	for {
		select {
		case f, ok := <-frames:
			if !ok {
				return bytes, events
			}
			if strings.HasPrefix(f, "trace ") {
				bytes += len(f)
				events++
			}
		case <-deadline:
			return bytes, events
		}
	}
}

// managerWorkingSetBytes sums every agentops-manager container's own
// workingSetBytes, read off the kubelet's stats/summary (no metrics-server
// needed) rather than execing into the pod — it is distroless, same reason
// every other lane in this package that needs a cluster-level memory fact
// reads it this way.
func managerWorkingSetBytes(ctx context.Context, e *Env) (int64, error) {
	nodeOut, err := e.Cluster.Kubectl(ctx, "get", "nodes", "-o", "jsonpath={.items[0].metadata.name}")
	if err != nil {
		return 0, fmt.Errorf("listing nodes: %w %s", err, nodeOut)
	}
	node := strings.TrimSpace(nodeOut)
	raw, err := e.Cluster.Kubectl(ctx, "get", "--raw", "/api/v1/nodes/"+node+"/proxy/stats/summary")
	if err != nil {
		return 0, fmt.Errorf("reading the kubelet's stats summary: %w", err)
	}
	var summary struct {
		Pods []struct {
			PodRef struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"podRef"`
			Containers []struct {
				Memory struct {
					WorkingSetBytes int64 `json:"workingSetBytes"`
				} `json:"memory"`
			} `json:"containers"`
		} `json:"pods"`
	}
	if err := json.Unmarshal([]byte(raw), &summary); err != nil {
		return 0, fmt.Errorf("decoding the kubelet's stats summary: %w", err)
	}
	var total int64
	for _, p := range summary.Pods {
		if p.PodRef.Namespace != Namespace || !strings.HasPrefix(p.PodRef.Name, "agentops-manager-") {
			continue
		}
		for _, c := range p.Containers {
			total += c.Memory.WorkingSetBytes
		}
	}
	return total, nil
}
