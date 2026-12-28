package queues_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core/coretest"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/queues"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/queues/contract"
)

// composed builds the queues module ALONE over objs, with the manager answering
// status (nil: unreachable).
func composed(t *testing.T, status *kernel.ManagerStatus, objs ...*kernel.Object) http.Handler {
	t.Helper()
	cfg := coretest.Config()
	cfg.ManagerURL = "http://127.0.0.1:1"
	if status != nil {
		cfg.ManagerURL = coretest.StatusURL(t, status)
	}
	svc := coretest.Services(t, cfg, objs...)
	if err := queues.Compose(svc); err != nil {
		t.Fatalf("compose: %v", err)
	}
	return svc.Handler()
}

func fetch(t *testing.T, h http.Handler) contract.Queues {
	t.Helper()
	var q contract.Queues
	coretest.GetJSON(t, h, "/api/queues/summary", &q)
	return q
}

// The two queues are reported apart, and a wedged adapter is distinguished from
// one that is simply not polling — they look identical from outside and need
// different fixes.
func TestQueuesSeparatesStuckFromBusy(t *testing.T) {
	h := composed(t, &kernel.ManagerStatus{
		Queues: []kernel.QueueStat{
			{Adapter: "console", Queued: 3, OldestQueuedOpID: "send:1", OldestQueuedAgeSeconds: 600},
			{Adapter: "slack", Claimed: 1, OldestClaimedOpID: "topic:x", OldestClaimedAgeSeconds: 900},
			{Adapter: "telegram", Queued: 2, OldestQueuedOpID: "send:9", OldestQueuedAgeSeconds: 3},
		},
	}, coretest.Install()...)

	byAdapter := map[string]contract.DeliveryRow{}
	for _, row := range fetch(t, h).Delivery {
		byAdapter[row.Adapter] = row
	}
	if byAdapter["console"].Stuck != contract.StuckNothingClaiming {
		t.Fatalf("queued-and-old means nothing is claiming: %+v", byAdapter["console"])
	}
	if byAdapter["slack"].Stuck != contract.StuckAdapterWedged {
		t.Fatalf("claimed-and-old means an adapter is wedged: %+v", byAdapter["slack"])
	}
	if byAdapter["telegram"].Stuck != "" {
		t.Fatalf("a young backlog is busy, not stuck: %+v", byAdapter["telegram"])
	}
	if byAdapter["console"].OldestQueuedOpID != "send:1" {
		t.Fatalf("the row must name WHICH op is oldest: %+v", byAdapter["console"])
	}
	if byAdapter["console"].AdapterHealth != kernel.HealthOK {
		t.Fatalf("the serving adapter's own health must ride on the row: %+v", byAdapter["console"])
	}
}

// Without /status the delivery queue is UNAVAILABLE, not empty: it exists in no
// Kubernetes object, so "no rows" would read as "no ops pending".
func TestQueuesReportsManagerUnreachable(t *testing.T) {
	if q := fetch(t, composed(t, nil)); q.Error == "" {
		t.Fatal("an unreachable manager must be reported, not rendered as an empty queue")
	}
}

// A conversation with queued inputs, one with an inflight run stuck past the
// threshold, and one at the capacity ceiling.
func TestQueuesWorkRowsAndStuckReasons(t *testing.T) {
	old := time.Now().Add(-20 * time.Minute).Format(time.RFC3339)
	objs := append(coretest.Install(),
		coretest.Obj("conversations", "waiting", "1",
			`{"profileRef":{"name":"k8s-engineer"},"channelRefs":[{"name":"console"},{"name":"console"}],"inputs":[{"text":"hi"}]}`,
			`{"phase":"Pending"}`),
		coretest.Obj("conversations", "hung", "1",
			`{"profileRef":{"name":"k8s-engineer"},"channelRefs":[{"name":"console"}]}`,
			`{"phase":"Working","inflight":{"runId":"r1","dispatchedAt":"`+old+`"}}`),
		coretest.Obj("conversations", "idle", "1",
			`{"profileRef":{"name":"k8s-engineer"},"channelRefs":[{"name":"console"}]}`,
			`{"phase":"Idle"}`),
	)
	// at the capacity ceiling: InUse >= Max makes the Pending row report
	// StuckAtCeiling instead of nothing
	st := &kernel.ManagerStatus{}
	st.RuntimeSlots.InUse, st.RuntimeSlots.Max = 5, 5

	byName := map[string]contract.WorkRow{}
	for _, row := range fetch(t, composed(t, st, objs...)).Work {
		byName[row.Conversation] = row
	}
	if _, ok := byName["idle"]; ok {
		t.Fatal("a conversation with nothing queued and nothing inflight must not appear in the work queue")
	}
	if r := byName["waiting"]; r.Queued != 1 || r.Stuck != contract.StuckAtCeiling {
		t.Fatalf("waiting-at-ceiling row wrong: %+v", r)
	}
	if r := byName["hung"]; r.Inflight != "r1" || r.Stuck != contract.StuckRuntimeHung {
		t.Fatalf("a long-inflight run must report StuckRuntimeHung: %+v", r)
	}
}

// The manager's /status reports the members pool as an additive sibling of
// runtimeSlots, and the queues must forward it as its own sibling of capacity
// rather than drop it.
func TestQueuesForwardsTheMembersPoolAlongsideCapacity(t *testing.T) {
	st := &kernel.ManagerStatus{}
	st.RuntimeSlots.InUse, st.RuntimeSlots.Max, st.RuntimeSlots.Waiting = 2, 5, 0
	st.MemberSlots.InUse, st.MemberSlots.Max, st.MemberSlots.Waiting = 5, 5, 3

	q := fetch(t, composed(t, st, coretest.Install()...))
	if q.Capacity.InUse != 2 || q.Capacity.Max != 5 {
		t.Fatalf("conversations pool must stay untouched by the members pool: %+v", q.Capacity)
	}
	if q.Members == nil {
		t.Fatal("members pool must be forwarded, not dropped")
	}
	if q.Members.InUse != 5 || q.Members.Max != 5 || q.Members.Waiting != 3 {
		t.Fatalf("members pool forwarded wrong: %+v", q.Members)
	}
}

// A Closed conversation is INERT and can carry unpruned spec.inputs forever. It
// must not be listed as ordinary work, identical to one genuinely waiting.
func TestQueuesExcludesClosedConversationsFromWork(t *testing.T) {
	objs := append(coretest.Install(),
		coretest.Obj("conversations", "waiting", "1",
			`{"profileRef":{"name":"k8s-engineer"},"channelRefs":[{"name":"console"}],"inputs":[{"text":"hi"}]}`,
			`{"phase":"Pending"}`),
		coretest.Obj("conversations", "closed-with-leftover-input", "1",
			`{"profileRef":{"name":"k8s-engineer"},"channelRefs":[{"name":"console"}],"inputs":[{"text":"hi"}]}`,
			`{"phase":"Closed"}`),
	)
	byName := map[string]bool{}
	for _, row := range fetch(t, composed(t, &kernel.ManagerStatus{}, objs...)).Work {
		byName[row.Conversation] = true
	}
	if !byName["waiting"] {
		t.Fatalf("an open conversation with pending input must be in the work queue: %v", byName)
	}
	if byName["closed-with-leftover-input"] {
		t.Fatalf("a closed conversation must never be in the work queue, got %v", byName)
	}
}

func TestQueuesRegistersUnderItsPrefixAndRequiresAuth(t *testing.T) {
	svc := coretest.Services(t, coretest.Config())
	if err := queues.Compose(svc); err != nil {
		t.Fatal(err)
	}
	if mods := svc.Registry.List().Modules; len(mods) != 1 || mods[0].ID != "queues" {
		t.Fatalf("modules = %+v", mods)
	}
	rec := httptest.NewRecorder()
	svc.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/queues/summary", http.NoBody)) //nolint:noctx // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", rec.Code)
	}
	if err := queues.Compose(svc); err == nil {
		t.Fatal("composing twice must be refused")
	}
}
