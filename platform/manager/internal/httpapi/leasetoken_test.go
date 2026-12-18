package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
)

// The lease token is the bus's credential. It is on neither kube-readable
// surface — the stored Conversation or the /state wire — and every report
// resolves it from the bus at use.
func TestTheLeaseTokenIsOnNeitherTheStoredConversationNorTheStateWire(t *testing.T) {
	f := newClaimFixture(t)
	run := f.ask(t, testConsumer)
	token := f.task(t).Lease.Token

	var stored agentopsv1alpha1.Conversation
	key := types.NamespacedName{Namespace: "agent-ops", Name: testConvo}
	if err := f.s.Client.Get(context.Background(), key, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status.Inflight == nil || stored.Status.Inflight.RunID != run || stored.Status.Inflight.TaskUID == "" {
		t.Fatalf("stored inflight = %+v, want the run and its task uid", stored.Status.Inflight)
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	assertNoToken(t, "stored Conversation", string(raw), token)

	list := call(f.s.handleStateConversationsList, http.MethodGet, "/state/conversations", "")
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"taskUid"`) {
		t.Fatalf("GET /state/conversations = %d %s, want 200 naming the inflight task", list.Code, list.Body)
	}
	assertNoToken(t, "/state/conversations", list.Body.String(), token)
}

func assertNoToken(t *testing.T, where, body, token string) {
	t.Helper()
	if strings.Contains(body, token) || strings.Contains(body, "leaseToken") {
		t.Fatalf("%s carries the lease token: %s", where, body)
	}
}

// Renew and fail work with no token on the record (see the done tests above),
// and a report that
// names the recorded run and consumer still cannot reach a claim the bus has
// since handed to another consumer — the residual window where the record has
// not yet caught up with a new claim.
func TestAReportCannotRenewOrFailAClaimAnotherConsumerNowHolds(t *testing.T) {
	f := newClaimFixture(t)
	run := f.ask(t, testConsumer)
	f.backing.Advance(f.backing.LeaseDuration() + time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	taken, err := f.s.Bus.(commandbus.KeyClaimer).ClaimKey(ctx, convinput.Queue, testConvo, "pod-b")
	if err != nil || taken.Lease.Holder != "pod-b" {
		t.Fatalf("ClaimKey = %+v, %v, want pod-b to take the lapsed claim", taken, err)
	}

	for name, rec := range map[string]func() int{
		"renew": func() int {
			return call(f.s.handleWorkRenew, http.MethodPost, "/work/renew", f.body(run, testConsumer)).Code
		},
		"failed": func() int {
			return call(f.s.handleWorkFailed, http.MethodPost, "/work/failed", f.failedBody(run, testConsumer, "timeout")).Code
		},
	} {
		if code := rec(); code != http.StatusConflict {
			t.Errorf("%s of a claim pod-b holds = %d, want 409", name, code)
		}
	}
	if task := f.task(t); task.State != commandbus.StateRunning || task.Lease.Token != taken.Lease.Token {
		t.Fatalf("task = %+v, want pod-b's claim untouched", task)
	}
}
