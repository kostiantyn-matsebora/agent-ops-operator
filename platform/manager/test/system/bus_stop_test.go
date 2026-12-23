//go:build system

package system

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// 8.1 (command-query-processor-library) — a stopped bus refuses an ASYNC
// accept and leaves a SYNC read alone.
//
// What only a real cluster decides: lib/cqrs-command's Post is a durable
// Submit to the Transport, so with the bus servers withdrawn an accept verb
// has nowhere to write and must refuse rather than answer 202 for work it
// never recorded. A sync read never touches the Transport (processor.go: Send
// "touches no async transport and creates no task"), so it keeps answering.
//
// The bus rides the state store's own nats bundle at the chart default
// (agentops-nats, see this pack's async_system_test.go header), so stopping
// it also withdraws the conversation/signal STATE store. The sync endpoint is
// therefore chosen to be independent of BOTH: GET /channel/vocabulary composes
// the builtins and the Ready pipelines/coordinators from the Kubernetes API
// (wiring CRs, never the nats state store), so it answers 200 throughout.
// /healthz is asserted beside it as the floor. GET /status is deliberately NOT
// used: it lists conversations from the state store and fails with the bundle
// down, so it cannot prove the sync path survives a stopped bus.
//
// The async verb is POST /command/conversations/{name}/close. With the whole
// bundle down it is refused (never 202, no task id): either the accept's own
// Submit fails (written as 500 by handleCommandClose) or the conversation
// lookup that precedes it cannot reach the state store (404, "unknown
// conversation"). Both are a refusal that accepted nothing; the lane asserts
// that, not which of the two answered, since the pack cannot tell the two
// bundles apart at the chart default. The library's own
// "no async transport configured" (CodeUnavailable, 503) is the nil-Transport
// case, unit-pinned in lib/cqrs-command and not reachable on a running
// install, whose Transport is always wired.
func TestBusStopSyncStillAnswersAsyncRefusesThenRecovers(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())
	adapterAuth := bearerPrefix + e.Values.AdapterToken

	fp := "e2e-bus-stop-" + stamp
	e.PostTask(t, SourceTasks, fp, "echo "+fp)
	conv := e.ConversationFor(t, fp, 2*time.Minute)
	e.WaitRun(t, conv.Name, 1, 3*time.Minute)

	// Registered BEFORE the risky call: the bundle comes back even if an
	// assertion below fails.
	t.Cleanup(func() {
		scaleNatsStatefulSet(t, context.Background(), e, 3)
	})
	scaleNatsStatefulSet(t, ctx, e, 0)

	waitFor(t, "the async close to be refused with the bus stopped", 3*time.Minute, func() (bool, error) {
		code, accepted := postCommandClose(t, e, conv.Name)
		return code != 202 && len(accepted.TaskIDs) == 0, nil
	})

	if code, _ := e.do(t, "GET", e.Manager.URL()+"/healthz", nil, ""); code != 200 {
		t.Fatalf("/healthz with the bus stopped: %d, want 200", code)
	}
	code, out := e.do(t, "GET", e.Manager.URL()+"/channel/vocabulary", nil, adapterAuth)
	if code != 200 || !strings.Contains(out, "entries") {
		t.Fatalf("a sync read (GET /channel/vocabulary) with the bus stopped: %d %q, want 200 with its result", code, out)
	}

	scaleNatsStatefulSet(t, ctx, e, 3)
	waitNatsStatefulSetReady(t, ctx, e, 3)

	waitFor(t, "the async close to be accepted again once the bus is back", 5*time.Minute, func() (bool, error) {
		code, accepted := postCommandClose(t, e, conv.Name)
		return code == 202 && len(accepted.TaskIDs) == 1, nil
	})
	waitFor(t, "the conversation closed after recovery", 3*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, conv.Name)
		return err == nil && c.Status.Phase == agentopsv1alpha1.ConversationClosed, nil
	})
}
