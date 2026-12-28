package source

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// The optional metrics backend: the success and failure paths of the client
// itself, against a real httptest.Server standing in for Prometheus/VictoriaMetrics
// rather than a mock of the HTTP client.

// With no backend configured the reader must refuse rather than dereference or
// return an empty series — every call site relies on this.
func TestNewMetricsReportsNoBackendWhenUnconfigured(t *testing.T) {
	m := NewMetrics(func() string { return "" })
	if m.Available() {
		t.Fatal("an empty URL must read as no backend, the signal that no window past the buffer exists")
	}
	if _, err := m.QueryRange(context.Background(), "up", time.Hour, time.Minute); !errors.Is(err, ErrNoMetricsBackend) {
		t.Fatalf("an unconfigured reader must refuse with ErrNoMetricsBackend, got %v", err)
	}
}

// A real Prometheus-shaped response is parsed into Series/Sample, including
// skipping a malformed value pair rather than failing the whole query.
func TestQueryRangeParsesPrometheusResponse(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path + "?" + r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[
			{"metric":{"pipeline":"k8s-ops"},"values":[[1000,"1.5"],[1015,"bad"],[1030,"2.5"]]}
		]}}`))
	}))
	defer srv.Close()

	m := NewMetrics(func() string { return srv.URL })
	series, err := m.QueryRange(context.Background(), `up{}`, time.Hour, 15*time.Second)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(series) != 1 || series[0].Labels["pipeline"] != "k8s-ops" {
		t.Fatalf("labels not carried through: %+v", series)
	}
	if len(series[0].Points) != 2 {
		t.Fatalf("the malformed pair must be skipped, not fail the query: %+v", series[0].Points)
	}
	if series[0].Points[0].Value != 1.5 || series[0].Points[1].Value != 2.5 {
		t.Fatalf("values not parsed: %+v", series[0].Points)
	}
	if gotPath == "" {
		t.Fatal("request never reached the backend")
	}
}

// A backend reporting status!=success (a query error, not a transport error)
// must surface the reported message.
func TestQueryRangeReportsBackendError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"error","error":"bad query"}`))
	}))
	defer srv.Close()
	m := NewMetrics(func() string { return srv.URL })
	_, err := m.QueryRange(context.Background(), "bad{", time.Hour, time.Minute)
	if err == nil {
		t.Fatal("want an error for a non-success status")
	}
}

// An HTTP-level failure (5xx) is a different branch from a query error.
func TestQueryRangeReportsHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	m := NewMetrics(func() string { return srv.URL })
	_, err := m.QueryRange(context.Background(), "up", time.Hour, time.Minute)
	if err == nil {
		t.Fatal("want an error for a 503 backend")
	}
}
