package overview_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core/coretest"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	configcontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/overview"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/overview/contract"
)

type fakeFindings []configcontract.Finding

func (f fakeFindings) Findings() []configcontract.Finding { return f }

func composed(t *testing.T, findings configcontract.Findings, cfg *core.Config, objs ...*kernel.Object) http.Handler {
	t.Helper()
	svc := coretest.Services(t, cfg, objs...)
	if err := overview.Compose(svc, findings); err != nil {
		t.Fatalf("compose: %v", err)
	}
	return svc.Handler()
}

// The overview names every image, reports pod-level failure, and rolls up every
// non-True condition. An operations console that cannot see a CrashLoopBackOff
// is not one, which is why the pod read grant exists.
func TestOverviewReportsInstallFactsAndProblems(t *testing.T) {
	findings := fakeFindings{{Kind: "pipelines", Name: "broken", Check: "DanglingRef", Reason: "MissingProfile"}}
	h := composed(t, findings, coretest.Config(), coretest.Install()...)

	var out contract.Overview
	coretest.GetJSON(t, h, "/api/overview/summary", &out)

	byName := map[string]contract.WorkloadInfo{}
	for _, wl := range out.Workloads {
		byName[wl.Name] = wl
	}
	mgr := byName["agentops-manager"]
	if mgr.Image != "example/manager:0.22.0" || !strings.Contains(mgr.Digest, "sha256:") {
		t.Fatalf("manager image/digest missing: %+v", mgr)
	}
	slack := byName["agentops-adapter-slack"]
	if slack.Restarts != 7 || !strings.Contains(slack.Problem, "CrashLoopBackOff") {
		t.Fatalf("pod-level failure not surfaced: %+v", slack)
	}
	if len(out.Runtimes) != 1 || out.Runtimes[0].Image != "example/runtime:1" {
		t.Fatalf("runtime images missing: %+v", out.Runtimes)
	}

	// every non-True condition, plus the pod, plus derived findings — each
	// labelled with WHERE it came from
	sources := map[string]int{}
	orphan := false
	for _, p := range out.Problems {
		sources[p.Source]++
		orphan = orphan || (p.Kind == "signalsources" && p.Name == "orphan" && p.Type == "Wired")
	}
	if sources[contract.SourceReported] == 0 || sources[contract.SourcePod] == 0 || sources[contract.SourceDerived] == 0 {
		t.Fatalf("problem rollup must carry all three sources: %+v", out.Problems)
	}
	if !orphan {
		t.Fatalf("the unclaimed source must appear in the rollup: %+v", out.Problems)
	}
	if len(out.Unavailable) != 0 {
		t.Fatalf("nothing is unavailable with the findings wired: %v", out.Unavailable)
	}
}

// The overview composes alone: with the config module absent it still answers,
// goes without the derived findings and says which module it could not read.
func TestOverviewComposesAloneAndNamesTheAbsentModule(t *testing.T) {
	h := composed(t, nil, coretest.Config(), coretest.Install()...)

	var out contract.Overview
	coretest.GetJSON(t, h, "/api/overview/summary", &out)
	if len(out.Unavailable) != 1 || out.Unavailable[0] != "config" {
		t.Fatalf("an absent config module must be named: %v", out.Unavailable)
	}
	for _, p := range out.Problems {
		if p.Source == contract.SourceDerived {
			t.Fatalf("no derived problem without the config module: %+v", p)
		}
	}
	if len(out.Problems) == 0 {
		t.Fatal("reported and pod problems must survive an absent config module")
	}
}

func TestAbsentModuleRefusalIsTyped(t *testing.T) {
	if err := core.Absent("config"); !errors.Is(err, core.ErrModuleAbsent) {
		t.Fatalf("Absent must satisfy errors.Is(ErrModuleAbsent): %v", err)
	}
}

// Every route of the module sits under /api/overview/, and the module is listed.
func TestOverviewRegistersUnderItsPrefix(t *testing.T) {
	svc := coretest.Services(t, coretest.Config())
	if err := overview.Compose(svc, nil); err != nil {
		t.Fatal(err)
	}
	mods := svc.Registry.List().Modules
	if len(mods) != 1 || mods[0].ID != "overview" {
		t.Fatalf("modules = %+v", mods)
	}
	// the registry refuses a route outside the prefix, so registration succeeding
	// is the assertion; a second composition is refused, not doubled
	if err := overview.Compose(svc, nil); err == nil {
		t.Fatal("composing twice must be refused")
	}
}

func TestOverviewRoutesRequireAuthentication(t *testing.T) {
	h := composed(t, nil, coretest.Config())
	for _, path := range []string{"/api/overview/summary", "/api/overview/charts", "/api/overview/charts/throughput"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, http.NoBody)) //nolint:noctx // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: want 401, got %d", path, rec.Code)
		}
	}
}

// With no metrics backend the history answers 501 with the reason and the value
// to set, never a 200 with an empty series the UI could only render as quiet.
func TestHistoryWithNoBackendIsNotImplemented(t *testing.T) {
	h := composed(t, nil, coretest.Config())
	rec := coretest.Do(h, http.MethodGet, "/api/overview/charts/throughput", "")
	if rec.Code != http.StatusNotImplemented || !strings.Contains(rec.Body.String(), "console.metrics.url") {
		t.Fatalf("no backend = %d %s", rec.Code, rec.Body.String())
	}
	var list contract.Charts
	coretest.GetJSON(t, h, "/api/overview/charts", &list)
	if list.Available {
		t.Fatal("no backend must read as unavailable")
	}
}

// History over a real (fake) backend: the success path, the unknown-chart 404
// and the backend-failure 502.
func TestHistoryOverABackend(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.RawQuery, "histogram_quantile") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[]}}`))
	}))
	defer srv.Close()
	cfg := coretest.Config()
	cfg.MetricsURL = srv.URL
	h := composed(t, nil, cfg)

	var hist contract.History
	coretest.GetJSON(t, h, "/api/overview/charts/throughput?windowSeconds=60", &hist)
	if !hist.Aggregate || !hist.Available || hist.WindowSeconds != 60 {
		t.Fatalf("history = %+v", hist)
	}
	if rec := coretest.Do(h, http.MethodGet, "/api/overview/charts/not-a-real-chart", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("an unknown chart must 404, got %d", rec.Code)
	}
	if rec := coretest.Do(h, http.MethodGet, "/api/overview/charts/runDurationP95", ""); rec.Code != http.StatusBadGateway {
		t.Fatalf("a failing backend must be a 502, got %d", rec.Code)
	}
	var list contract.Charts
	coretest.GetJSON(t, h, "/api/overview/charts", &list)
	if !list.Available || len(list.Charts) == 0 {
		t.Fatalf("a configured backend must report itself available: %+v", list)
	}
}

// The session says whether history charts exist, so the page offers them only then.
func TestSessionCarriesMetricsOnlyWithABackend(t *testing.T) {
	var off map[string]any
	coretest.GetJSON(t, composed(t, nil, coretest.Config()), "/api/session", &off)
	if off["metrics"] != false {
		t.Fatalf("no backend: %v", off)
	}
	cfg := coretest.Config()
	cfg.MetricsURL = "http://metrics.invalid"
	var on map[string]any
	coretest.GetJSON(t, composed(t, nil, cfg), "/api/session", &on)
	if on["metrics"] != true {
		t.Fatalf("a configured backend: %v", on)
	}
}
