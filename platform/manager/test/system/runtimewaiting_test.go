//go:build system

package system

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// runtime-trace, activity-telemetry's "An image pull is visible before the
// deadline" scenario — THE KUBELET, whose real ImagePullBackOff/ErrImagePull
// classification the unit suite (rec_runtimewaiting_test.go) cannot produce:
// envtest's fake Pod status is written by the test itself, never by a real
// image puller. `.invalid` (RFC 2606) never resolves, so the pull fails fast
// and deterministically, the same trick workspace_test.go already uses for an
// unreachable git repository.
//
// The scenario itself says "without waiting for the pod to be reaped" — this
// lane proves exactly that and stops there, rather than waiting out the
// ten-minute start deadline the image-unavailable reason is never reaped
// before. Cleanup deletes the conversation directly, same as any other lane
// here that never lets its run finish.
func TestRuntimeWaitingSurfacesAnUnpullableImageBeforeReap(t *testing.T) {
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())

	rt := &agentopsv1alpha1.AgentRuntime{ObjectMeta: metav1.ObjectMeta{Name: "e2e-unpullable-" + stamp}}
	rt.Spec.Image = "example.invalid/agentops-e2e-nonexistent:fixed"
	rt.Spec.ContextStorage = agentopsv1alpha1.ContextStorage("volume")
	rt.Spec.IdleTTLMinutes = 1
	mustCreate(t, e.K, rt)

	src := source("e2e-unpullable-src-"+stamp, "e2e", nil)
	mustCreate(t, e.K, src)
	p := pipeline("e2e-unpullable-"+stamp, ProfileStub, []string{src.Name}, []string{ChannelConsole})
	p.Spec.RuntimeRef = &agentopsv1alpha1.ObjectRef{Name: rt.Name}
	mustCreate(t, e.K, p)
	if err := waitPipelineReady(ctx, e.K, p.Name, 2*time.Minute); err != nil {
		t.Fatal(err)
	}

	fp := "e2e-unpullable-run-" + stamp
	e.PostTask(t, src.Name, fp, "echo should-never-run")
	conv := e.ConversationFor(t, fp, 2*time.Minute)
	t.Cleanup(func() {
		_ = e.K.Delete(context.Background(), &agentopsv1alpha1.Conversation{ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: conv.Name}})
	})

	type hop struct {
		Detail string `json:"detail"`
	}
	var got []hop
	waitFor(t, "a runtime.waiting event naming the unavailable image", 3*time.Minute, func() (bool, error) {
		code, out := e.do(t, "GET", e.Manager.URL()+"/activity?limit=10000", nil, bearerPrefix+e.Values.AdapterToken)
		if code != 200 {
			return false, fmt.Errorf("GET /activity: %d %s", code, out)
		}
		var feed struct {
			Events []struct {
				Kind         string `json:"kind"`
				Conversation string `json:"conversation"`
				Status       string `json:"status"`
				Detail       string `json:"detail"`
			} `json:"events"`
		}
		if err := json.Unmarshal([]byte(out), &feed); err != nil {
			return false, err
		}
		got = nil
		for _, ev := range feed.Events {
			if ev.Conversation != conv.Name || ev.Kind != "runtime.waiting" {
				continue
			}
			if ev.Status != "ok" {
				t.Fatalf("runtime.waiting status = %q, want ok: %+v", ev.Status, ev)
			}
			got = append(got, hop{Detail: ev.Detail})
		}
		return len(got) > 0, nil
	})

	if !strings.HasPrefix(got[0].Detail, "ImageUnavailable: ") {
		t.Fatalf("detail = %q, want it to start with the image-unavailable reason", got[0].Detail)
	}

	// Without waiting for the pod to be reaped (the scenario's own words):
	// the conversation must still have no finished run, confirming the event
	// was read while the pod was still stuck, not after some later outcome.
	live, err := e.K.Conversation(ctx, conv.Name)
	if err != nil {
		t.Fatal(err)
	}
	if len(live.Status.Runs) != 0 {
		t.Fatalf("a conversation stuck on an unpullable image must report no runs: %+v", live.Status.Runs)
	}
}
