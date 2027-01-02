package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelsmod "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/tracehub"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

const traceStreamMaster = "trace-test-master"

// traceStreamFixture is what the trace stream's scope decision reads: a
// Channel bound to "telegram", a conversation bound to it, and a second,
// unbound conversation — the shape every subscriber-kind test below seeds.
type traceStreamFixture struct {
	bound, unbound *agentopsv1alpha1.Conversation
}

func newTraceStreamFixture() traceStreamFixture {
	bound := &agentopsv1alpha1.Conversation{}
	bound.Name, bound.Namespace = "conv-bound", "agent-ops"
	bound.UID = "conv-bound"
	bound.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "tg-main"}}

	unbound := &agentopsv1alpha1.Conversation{}
	unbound.Name, unbound.Namespace = "conv-unbound", "agent-ops"
	unbound.UID = "conv-unbound"
	return traceStreamFixture{bound: bound, unbound: unbound}
}

// traceStreamServer builds a Server with the real trace hub and reach wired,
// a Channel "tg-main" served by the "telegram" adapter, and (optionally) a
// ChannelAdapter CR declaring stateAccess for the console.
func traceStreamServer(t *testing.T, stateAccessAdapters ...string) (*Server, traceStreamFixture) {
	t.Helper()
	fx := newTraceStreamFixture()
	ch := &agentopsv1alpha1.Channel{}
	ch.Name, ch.Namespace = "tg-main", "agent-ops"
	ch.Spec.Adapter = "telegram"

	objs := make([]client.Object, 0, 3+len(stateAccessAdapters))
	objs = append(objs, ch, fx.bound, fx.unbound)
	for _, name := range stateAccessAdapters {
		a := &agentopsv1alpha1.ChannelAdapter{}
		a.Name, a.Namespace = name, "agent-ops"
		a.Spec.StateAccess = true
		objs = append(objs, a)
	}
	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).WithObjects(objs...).Build()
	store := testConversations(t, c, "agent-ops")
	s := &Server{
		Reader: c, Client: c, Conversations: store, Runs: testRuns(t, c, "agent-ops"), Blobs: testBlobs(c, "agent-ops"),
		Namespaces:   kernel.Namespaces{Control: "agent-ops", Conversations: "agent-ops"},
		AdapterToken: traceStreamMaster,
		Trace:        tracehub.New(),
		TraceReach:   channelsmod.NewTraceReach(channelsmod.TraceReachDeps{Reader: c, Namespace: "agent-ops", Conversations: store}),
	}
	attachPeers(t, s, nil)
	return s, fx
}

type traceSSEEvent struct {
	event, data string
}

type traceStreamClient struct {
	t      *testing.T
	cancel context.CancelFunc
	events chan traceSSEEvent
	status int
}

func openTraceStream(t *testing.T, base, query, token string) *traceStreamClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/channel/trace/stream?"+query, http.NoBody)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req) //nolint:bodyclose // closed below: either immediately (non-200) or by the streaming goroutine's defer
	if err != nil {
		cancel()
		t.Fatalf("open trace stream: %v", err)
	}
	cl := &traceStreamClient{t: t, cancel: cancel, events: make(chan traceSSEEvent, 64), status: resp.StatusCode}
	t.Cleanup(cancel)
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		close(cl.events)
		return cl
	}
	go func() {
		defer resp.Body.Close()
		defer close(cl.events)
		sc := bufio.NewScanner(resp.Body)
		var cur traceSSEEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if cur.event != "" {
					cl.events <- cur
				}
				cur = traceSSEEvent{}
			case strings.HasPrefix(line, "event: "):
				cur.event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				cur.data = strings.TrimPrefix(line, "data: ")
			}
		}
	}()
	return cl
}

func (c *traceStreamClient) next(deadline time.Duration) (traceSSEEvent, bool) {
	c.t.Helper()
	select {
	case ev, ok := <-c.events:
		return ev, ok
	case <-time.After(deadline):
		return traceSSEEvent{}, false
	}
}

func (c *traceStreamClient) expectQuiet(d time.Duration) {
	c.t.Helper()
	if ev, ok := c.next(d); ok {
		c.t.Fatalf("unexpected frame: %+v", ev)
	}
}

func publishTrace(s *Server, conversationID, text string) {
	data, _ := json.Marshal(map[string]any{"convo": conversationID, "text": text})
	s.Trace.Publish(context.Background(), tracehub.Event{Conversation: conversationID, Data: data})
}

// A stateAccess adapter (the console) sees every conversation's trace,
// bound or not.
func TestTraceStreamAStateAccessAdapterSeesEveryConversation(t *testing.T) {
	s, fx := traceStreamServer(t, "console")
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	c := openTraceStream(t, srv.URL, "adapter=console", traceStreamMaster)
	if c.status != http.StatusOK {
		t.Fatalf("status = %d", c.status)
	}
	publishTrace(s, string(fx.unbound.UID), "unbound-hello")
	ev, ok := c.next(2 * time.Second)
	if !ok || ev.event != "trace" || !strings.Contains(ev.data, "unbound-hello") {
		t.Fatalf("event = %+v, ok=%v, want the unbound conversation's trace", ev, ok)
	}
}

// A channel-scoped adapter sees only the conversations bound to its own
// channel, never an unbound one.
func TestTraceStreamAChannelScopedAdapterSeesOnlyItsOwnReach(t *testing.T) {
	s, fx := traceStreamServer(t) // no stateAccess adapter registered
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	c := openTraceStream(t, srv.URL, "adapter=telegram", traceStreamMaster)
	if c.status != http.StatusOK {
		t.Fatalf("status = %d", c.status)
	}
	publishTrace(s, string(fx.unbound.UID), "should-not-arrive")
	publishTrace(s, string(fx.bound.UID), "bound-hello")

	ev, ok := c.next(2 * time.Second)
	if !ok || ev.event != "trace" || !strings.Contains(ev.data, "bound-hello") {
		t.Fatalf("event = %+v, ok=%v, want only the bound conversation's trace", ev, ok)
	}
	c.expectQuiet(300 * time.Millisecond)
}

// A Coordinator member's trace reaches a subscriber scoped to the member's
// root, through TraceReach's CausedBy walk.
func TestTraceStreamAMembersTraceReachesTheRootsSubscriber(t *testing.T) {
	s, fx := traceStreamServer(t)
	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", "agent-ops"
	member.UID = "member-1"
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: string(fx.bound.UID), Entry: "scout"}
	if err := s.Client.Create(context.Background(), member); err != nil {
		t.Fatalf("create member: %v", err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	c := openTraceStream(t, srv.URL, "adapter=telegram", traceStreamMaster)
	if c.status != http.StatusOK {
		t.Fatalf("status = %d", c.status)
	}
	publishTrace(s, string(member.UID), "member-hello")
	ev, ok := c.next(2 * time.Second)
	if !ok || !strings.Contains(ev.data, "member-hello") {
		t.Fatalf("event = %+v, ok=%v, want the member's trace through its bound root", ev, ok)
	}
}

// A late subscriber — connecting after a publish — never sees it: the hub
// keeps no backlog (design D3/D4).
func TestTraceStreamALateSubscriberGetsOnlyWhatIsPostedAfterItConnects(t *testing.T) {
	s, fx := traceStreamServer(t)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	publishTrace(s, string(fx.bound.UID), "before-connect")

	c := openTraceStream(t, srv.URL, "adapter=telegram", traceStreamMaster)
	if c.status != http.StatusOK {
		t.Fatalf("status = %d", c.status)
	}
	publishTrace(s, string(fx.bound.UID), "after-connect")

	ev, ok := c.next(2 * time.Second)
	if !ok || !strings.Contains(ev.data, "after-connect") {
		t.Fatalf("event = %+v, ok=%v, want only the post-connect event", ev, ok)
	}
	c.expectQuiet(300 * time.Millisecond)
}

func TestTraceStreamRefusals(t *testing.T) {
	s, _ := traceStreamServer(t)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	if c := openTraceStream(t, srv.URL, "", traceStreamMaster); c.status != http.StatusBadRequest {
		t.Errorf("missing adapter = %d, want 400", c.status)
	}
	scoped := channelsdomain.DeriveAdapterToken(traceStreamMaster, "telegram")
	other := &agentopsv1alpha1.ChannelAdapter{ObjectMeta: metav1.ObjectMeta{Name: "telegram", Namespace: "agent-ops"}}
	if err := s.Client.Create(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	if c := openTraceStream(t, srv.URL, "adapter=slack", scoped); c.status != http.StatusForbidden {
		t.Errorf("another adapter's scope = %d, want 403", c.status)
	}
	if c := openTraceStream(t, srv.URL, "adapter=telegram&bogus=1", traceStreamMaster); c.status != http.StatusBadRequest {
		t.Errorf("unknown query param = %d, want 400", c.status)
	}
}
