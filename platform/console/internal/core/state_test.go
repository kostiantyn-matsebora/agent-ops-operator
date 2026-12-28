package core

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// stateServer answers the manager's /state/* surface with canned bodies and
// records the bearer token each request carried.
func stateServer(t *testing.T, routes map[string]string, gotAuth *string) *StateSource {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotAuth != nil {
			*gotAuth = r.Header.Get("Authorization")
		}
		body, ok := routes[r.URL.Path]
		if !ok {
			http.Error(w, "nope", http.StatusNotFound)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/stream") {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return NewStateSource(&Config{ManagerURL: srv.URL + "/", AdapterToken: "tok"})
}

const convRecord = `{"name":"c1","id":"u1","revision":"7","createdAt":"2026-01-01T00:00:00Z","deletionRequestedAt":"2026-01-02T00:00:00Z","spec":{"a":1},"status":{"phase":"Idle"}}`

func TestStateSourceListMapsRecordsToObjects(t *testing.T) {
	var auth string
	s := stateServer(t, map[string]string{"/state/conversations": `{"revision":"9","items":[` + convRecord + `]}`}, &auth)
	objs, rev, err := s.List(context.Background(), "conversations")
	if err != nil || rev != "9" || len(objs) != 1 {
		t.Fatalf("List = %v, %q, %v", objs, rev, err)
	}
	o := objs[0]
	if o.Metadata.Name != "c1" || o.Metadata.UID != "u1" || o.Metadata.ResourceVersion != "7" ||
		o.Metadata.DeletionTimestamp != "2026-01-02T00:00:00Z" || o.Kind != "conversations" {
		t.Fatalf("mapped object = %+v", o)
	}
	if auth != "Bearer tok" {
		t.Fatalf("Authorization = %q", auth)
	}
}

func TestStateSourceRefusesAKindItDoesNotServe(t *testing.T) {
	s := stateServer(t, nil, nil)
	if _, _, err := s.List(context.Background(), "pipelines"); err == nil {
		t.Fatal("List of a non-state kind must fail")
	}
	if err := s.Watch(context.Background(), "pipelines", "", nil); err == nil {
		t.Fatal("Watch of a non-state kind must fail")
	}
	if _, err := s.Get(context.Background(), "signals", "x"); err == nil {
		t.Fatal("Get of a signal must fail: no such endpoint")
	}
}

func TestStateSourceGetAndHTTPError(t *testing.T) {
	s := stateServer(t, map[string]string{"/state/conversations/c1": convRecord}, nil)
	o, err := s.Get(context.Background(), "conversations", "c1")
	if err != nil || o.Metadata.Name != "c1" {
		t.Fatalf("Get = %v, %v", o, err)
	}
	_, err = s.Get(context.Background(), "conversations", "missing")
	var ae *apiError
	if !errors.As(err, &ae) || ae.Code != http.StatusNotFound {
		t.Fatalf("missing conversation error = %v, want a 404 apiError", err)
	}
}

func TestStateSourceWatchTranslatesFrames(t *testing.T) {
	stream := ": keep-alive\n\n" +
		"event: put\nid: 11\ndata: " + convRecord + "\n\n" +
		"event: delete\nid: 12\ndata: {\"name\":\"c1\"}\n\n" +
		"event: bookmark\nid: 13\ndata: {}\n\n"
	s := stateServer(t, map[string]string{"/state/conversations/stream": stream}, nil)
	var got []string
	err := s.Watch(context.Background(), "conversations", "5", func(ev string, o *Object) {
		got = append(got, ev+":"+o.Metadata.ResourceVersion)
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := "ADDED:11 DELETED:12 BOOKMARK:13"; strings.Join(got, " ") != want {
		t.Fatalf("events = %v, want %s", got, want)
	}
}

func TestStateSourceWatchResyncExpiresTheWatch(t *testing.T) {
	s := stateServer(t, map[string]string{"/state/signals/stream": "event: resync\nid: 1\ndata: {}\n\n"}, nil)
	err := s.Watch(context.Background(), "signals", "", func(string, *Object) {})
	if !errors.Is(err, ErrWatchExpired) {
		t.Fatalf("resync = %v, want ErrWatchExpired", err)
	}
}

// TestStateSourceDoTimesOutRatherThanHangingForever: a backend dialled
// mid-rollout that accepts the connection and never answers must fail this
// one call, not block runKind's goroutine forever with no error to log and
// no further reconnect ever attempted — measured live as every console
// system test failing from the point the manager first churned onward
// (kube.go's own get() already bounds List/Get this way; do() did not).
func TestStateSourceDoTimesOutRatherThanHangingForever(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-block // never responds within the test's lifetime
	}))
	// close(block) before srv.Close(): Close() waits for the in-flight
	// handler above to return, which it cannot do until the channel is
	// closed — reversing this order deadlocks the test itself.
	defer func() { close(block); srv.Close() }()
	s := NewStateSource(&Config{ManagerURL: srv.URL, AdapterToken: "tok"})

	_, err := s.do(context.Background(), "/state/conversations", "application/json", 50*time.Millisecond) //nolint:bodyclose // a timeout returns no response to close
	if err == nil {
		t.Fatal("do() with a bound timeout must fail rather than hang on a silent backend")
	}
}

// TestStateSourceWatchHasNoTimeout: the one caller allowed to sit open
// indefinitely — a resumable feed's whole point is to wait for the next
// change, so Watch must never carry do()'s bounded timeout the way
// List/Get do.
func TestStateSourceWatchHasNoTimeout(t *testing.T) {
	stream := "event: resync\nid: 1\ndata: {}\n\n"
	s := stateServer(t, map[string]string{"/state/conversations/stream": stream}, nil)
	if s.http.Timeout != 0 {
		t.Fatalf("StateSource's own client.Timeout = %v, want 0 (per-call timeouts are applied in do(), never on the shared client)", s.http.Timeout)
	}
}

func TestApplySSEFrameRejectsMalformedData(t *testing.T) {
	for _, ev := range []string{"put", "delete"} {
		err := applySSEFrame("conversations", SSEFrame{Event: ev, Data: []byte("{")}, NewStateSource(&Config{}), func(string, *Object) {})
		if err == nil {
			t.Fatalf("%s frame with bad JSON must fail", ev)
		}
	}
}

func TestScanSSEStopsOnCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := ScanSSE(ctx, strings.NewReader("event: put\n\n"), func(SSEFrame) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("ScanSSE on a cancelled context = %v", err)
	}
}

type recordingSource struct{ name string }

func (r recordingSource) List(context.Context, string) ([]*Object, string, error) {
	return []*Object{{Kind: r.name}}, r.name, nil
}
func (r recordingSource) Get(context.Context, string, string) (*Object, error) {
	return &Object{Kind: r.name}, nil
}
func (r recordingSource) Watch(_ context.Context, _, _ string, fn func(string, *Object)) error {
	fn("ADDED", &Object{Kind: r.name})
	return nil
}

func TestCompositeSourceRoutesStateKindsToTheManager(t *testing.T) {
	c := NewCompositeSource(recordingSource{"kube"}, recordingSource{"state"})
	for kind, want := range map[string]string{"conversations": "state", "signals": "state", "pipelines": "kube"} {
		_, rev, _ := c.List(context.Background(), kind)
		o, _ := c.Get(context.Background(), kind, "x")
		var watched string
		_ = c.Watch(context.Background(), kind, "", func(_ string, o *Object) { watched = o.Kind })
		if rev != want || o.Kind != want || watched != want {
			t.Fatalf("%s routed to list=%s get=%s watch=%s, want %s", kind, rev, o.Kind, watched, want)
		}
	}
}

func TestStateSourceReportsAFirstPutAsAddedThenModified(t *testing.T) {
	stream := "event: put\nid: 1\ndata: " + convRecord + "\n\n" +
		"event: put\nid: 2\ndata: " + convRecord + "\n\n" +
		"event: delete\nid: 3\ndata: {\"name\":\"c1\"}\n\n" +
		"event: put\nid: 4\ndata: " + convRecord + "\n\n"
	s := stateServer(t, map[string]string{
		"/state/conversations":        `{"revision":"0","items":[]}`,
		"/state/conversations/stream": stream,
	}, nil)
	if _, _, err := s.List(context.Background(), "conversations"); err != nil {
		t.Fatal(err)
	}
	var got []string
	_ = s.Watch(context.Background(), "conversations", "0", func(ev string, _ *Object) { got = append(got, ev) })
	if want := "ADDED MODIFIED DELETED ADDED"; strings.Join(got, " ") != want {
		t.Fatalf("events = %v, want %s", got, want)
	}
}

func TestStateSourceListedNamesAreNotAddedAgain(t *testing.T) {
	s := stateServer(t, map[string]string{
		"/state/conversations":        `{"revision":"9","items":[` + convRecord + `]}`,
		"/state/conversations/stream": "event: put\nid: 10\ndata: " + convRecord + "\n\n",
	}, nil)
	_, _, _ = s.List(context.Background(), "conversations")
	var got string
	_ = s.Watch(context.Background(), "conversations", "9", func(ev string, _ *Object) { got = ev })
	if got != "MODIFIED" {
		t.Fatalf("a listed name's put = %s, want MODIFIED", got)
	}
}
