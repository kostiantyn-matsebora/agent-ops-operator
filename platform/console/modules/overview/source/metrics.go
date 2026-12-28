// Package source is the overview module's readers of upstream systems: the
// cluster cache, the manager's status and the optional metrics backend.
package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/overview/contract"
)

// ErrNoMetricsBackend is returned when no metrics backend is configured. It is
// the honest "no window past the buffer exists", never an empty series.
var ErrNoMetricsBackend = errors.New("no metrics backend is configured")

const metricsTimeout = 15 * time.Second

// Metrics queries a Prometheus-compatible HTTP API. The URL is resolved on every
// call: the served Channel's config arrives after the process is up, so a client
// built once at startup would always see none for a chart-configured install.
type Metrics struct {
	url func() string
	// HTTP is the transport; a test replaces it.
	HTTP *http.Client
}

// NewMetrics builds the reader over a function reporting the configured URL, ""
// when none.
func NewMetrics(configuredURL func() string) *Metrics {
	return &Metrics{url: configuredURL, HTTP: &http.Client{Timeout: metricsTimeout}}
}

// Available reports whether a metrics backend is configured.
func (m *Metrics) Available() bool { return m.url() != "" }

// promResponse is the Prometheus HTTP API envelope.
type promResponse struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	Data   struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Metric map[string]string `json:"metric"`
			Values [][]any           `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

// QueryRange runs a range query. step is chosen by the caller from the window,
// so a week-long window does not ask for per-second resolution.
func (m *Metrics) QueryRange(ctx context.Context, query string, window, step time.Duration) ([]contract.Series, error) {
	base := m.url()
	if base == "" {
		return nil, ErrNoMetricsBackend
	}
	end := time.Now()
	q := url.Values{}
	q.Set("query", query)
	q.Set("start", strconv.FormatInt(end.Add(-window).Unix(), 10))
	q.Set("end", strconv.FormatInt(end.Unix(), 10))
	q.Set("step", strconv.Itoa(int(step.Seconds())))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/query_range?"+q.Encode(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build metrics request: %w", err)
	}
	resp, err := m.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query metrics backend: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, fmt.Errorf("metrics backend: %d", resp.StatusCode)
	}
	var out promResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode metrics response: %w", err)
	}
	if out.Status != "success" {
		return nil, fmt.Errorf("metrics backend: %s", out.Error)
	}
	return seriesOf(out), nil
}

// seriesOf maps the envelope to series, skipping a malformed value pair rather
// than failing the whole query.
func seriesOf(out promResponse) []contract.Series {
	series := make([]contract.Series, 0, len(out.Data.Result))
	for _, r := range out.Data.Result {
		s := contract.Series{Labels: r.Metric}
		for _, pair := range r.Values {
			if sample, ok := sampleOf(pair); ok {
				s.Points = append(s.Points, sample)
			}
		}
		series = append(series, s)
	}
	return series
}

func sampleOf(pair []any) (contract.Sample, bool) {
	if len(pair) != 2 {
		return contract.Sample{}, false
	}
	ts, _ := pair[0].(float64)
	raw, _ := pair[1].(string)
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return contract.Sample{}, false
	}
	return contract.Sample{TS: ts, Value: v}, true
}
