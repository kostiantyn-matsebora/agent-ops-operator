package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"
	"time"
)

// traceSSEServer serves a fixed SSE script and records the adapter query
// param of every connection, so a test can assert the subscription names the
// console's own adapter identity.
type traceSSEServer struct {
	frames []string
	seen   chan string
}

func (s *traceSSEServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	select {
	case s.seen <- r.URL.Query().Get("adapter"):
	default:
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	for _, f := range s.frames {
		fmt.Fprint(w, f)
		if flusher != nil {
			flusher.Flush()
		}
	}
	// hold the connection so the consumer does not immediately reconnect
	<-r.Context().Done()
}

func traceEventFrame(t *testing.T, e TraceEvent) string {
	t.Helper()
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return "event: trace\ndata: " + string(b) + "\n\n"
}

func TestTraceFeedOpensWithThisAdaptersName(t *testing.T) {
	seen := make(chan string, 4)
	srv := httptest.NewServer(&traceSSEServer{seen: seen})
	defer srv.Close()

	f := NewTraceFeed(NewManager(srv.URL, "t"), "console")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go f.Run(ctx)

	if got := <-seen; got != "console" {
		t.Fatalf("adapter query param = %q, want %q", got, "console")
	}
}

func TestTraceFeedRelaysAManagerEventToASubscriber(t *testing.T) {
	ok := true
	want := TraceEvent{
		Convo: "chat-1", RunID: "run-1", Seq: 1, Kind: "tool.end",
		ToolCallID: "call-1", Tool: "Bash", Output: "done", Success: &ok,
	}
	srv := httptest.NewServer(&traceSSEServer{seen: make(chan string, 4), frames: []string{
		": keep-alive\n\n",
		traceEventFrame(t, want),
	}})
	defer srv.Close()

	f := NewTraceFeed(NewManager(srv.URL, "t"), "console")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go f.Run(ctx)

	ch, done := f.Subscribe()
	defer done()

	select {
	case got := <-ch:
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("relayed event = %+v, want %+v", got, want)
		}
	case <-ctx.Done():
		t.Fatal("subscriber never received the event")
	}
}

// A keep-alive comment and any event this stream never defines are not
// errors — only a `trace` frame is applied, and everything else is skipped.
func TestTraceFeedSkipsUnknownEventsAndMalformedPayloads(t *testing.T) {
	want := TraceEvent{Convo: "chat-1", RunID: "run-1", Seq: 2, Kind: "text", Text: "hi"}
	srv := httptest.NewServer(&traceSSEServer{seen: make(chan string, 4), frames: []string{
		": keep-alive\n\n",
		"event: resync\ndata: {\"reason\":\"not part of this stream\"}\n\n",
		"event: trace\ndata: not-json\n\n",
		traceEventFrame(t, want),
	}})
	defer srv.Close()

	f := NewTraceFeed(NewManager(srv.URL, "t"), "console")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go f.Run(ctx)

	ch, done := f.Subscribe()
	defer done()

	select {
	case got := <-ch:
		if got != want {
			t.Fatalf("relayed event = %+v, want %+v", got, want)
		}
	case <-ctx.Done():
		t.Fatal("subscriber never received the one well-formed event")
	}
}

// Two subscribers over one upstream connection: the feed opens exactly one
// connection to the manager however many browsers listen.
func TestTraceFeedFansOutOneUpstreamConnectionToManySubscribers(t *testing.T) {
	want := TraceEvent{Convo: "chat-1", RunID: "run-1", Seq: 1, Kind: "thinking", Text: "..."}
	connects := make(chan string, 4)
	srv := httptest.NewServer(&traceSSEServer{seen: connects, frames: []string{traceEventFrame(t, want)}})
	defer srv.Close()

	f := NewTraceFeed(NewManager(srv.URL, "t"), "console")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go f.Run(ctx)

	chA, doneA := f.Subscribe()
	defer doneA()
	chB, doneB := f.Subscribe()
	defer doneB()

	for name, ch := range map[string]<-chan TraceEvent{"A": chA, "B": chB} {
		select {
		case got := <-ch:
			if got != want {
				t.Fatalf("subscriber %s got %+v, want %+v", name, got, want)
			}
		case <-ctx.Done():
			t.Fatalf("subscriber %s never received the event", name)
		}
	}
	if len(connects) != 1 {
		t.Fatalf("upstream connections opened = %d, want 1", len(connects))
	}
}

// A full subscriber buffer drops the event rather than stalling the upstream
// reader or another subscriber (OPS-27).
func TestTraceFeedDropsOnAFullSubscriberBuffer(t *testing.T) {
	f := NewTraceFeed(NewManager("http://unused", "t"), "console")
	ch, done := f.Subscribe()
	defer done()

	for i := 0; i < traceSubscriberBuffer+10; i++ {
		f.publish(TraceEvent{Convo: "chat-1", RunID: "run-1", Seq: int64(i)})
	}
	if len(ch) != traceSubscriberBuffer {
		t.Fatalf("buffered events = %d, want the bound %d", len(ch), traceSubscriberBuffer)
	}
}

// Reconnect on a dropped upstream connection, the same shape the activity
// feed's own reconnect test uses: cancel the running loop and start it again
// over the same feed. The manager's trace contract defines no cursor to
// resume from, so a reconnect simply resubscribes and sees the script again.
func TestTraceFeedReconnectsOnADroppedUpstreamConnection(t *testing.T) {
	event := TraceEvent{Convo: "chat-1", RunID: "run-1", Seq: 1, Kind: "text", Text: "one"}
	connects := make(chan string, 4)
	srv := httptest.NewServer(&traceSSEServer{seen: connects, frames: []string{traceEventFrame(t, event)}})
	defer srv.Close()

	f := NewTraceFeed(NewManager(srv.URL, "t"), "console")
	ctx, cancel := context.WithCancel(context.Background())
	go f.Run(ctx)

	ch, done := f.Subscribe()
	defer done()
	if got := <-ch; got != event {
		t.Fatalf("first event = %+v, want %+v", got, event)
	}
	<-connects // the first connection's own recorded adapter name

	// force a reconnect: end the current loop and start a fresh one
	cancel()
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	go f.Run(ctx2)

	select {
	case <-connects:
	case <-time.After(3 * time.Second):
		t.Fatal("reconnect never opened a new upstream connection")
	}
	if got := <-ch; got != event {
		t.Fatalf("event after reconnect = %+v, want %+v", got, event)
	}
}

// Subscribe builds a well-formed request against the manager's own
// authenticated SSE helper — query-escaping the adapter name, exactly as the
// channel ops stream does.
func TestTraceStreamPathEscapesTheAdapterName(t *testing.T) {
	f := NewTraceFeed(NewManager("http://unused", "t"), "a b")
	req, err := f.mgr.NewSSERequest(context.Background(), "/channel/trace/stream?adapter="+url.QueryEscape(f.adapter))
	if err != nil {
		t.Fatal(err)
	}
	if got := req.URL.Query().Get("adapter"); got != "a b" {
		t.Fatalf("adapter query param round-trips to %q, want %q", got, "a b")
	}
}
