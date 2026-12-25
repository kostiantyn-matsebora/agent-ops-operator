// The action table (action-processing spec): docs/contracts/actions.md names
// every action the manager performs, with its kind and trigger. These tests
// compare the page with the surface the code actually serves — a route or
// reconciler missing from the table fails the build, and a query row that
// names neither a read model nor a source of truth fails too.
package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	conversationstrigger "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/trigger"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	signalstrigger "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/trigger"

	ctrl "sigs.k8s.io/controller-runtime"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/cmd/manager/httpapi"
	channelstrigger "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/trigger"
	coordinationtrigger "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/trigger"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/reconcilers"
	wiringtrigger "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/trigger"
)

// actionsDocPath locates the action table from this package's directory,
// the same counting chartDir names once for the chart.
func actionsDocPath() string {
	return filepath.Join("..", "..", "..", "..", "docs", "contracts", "actions.md")
}

// docRow is one parsed markdown table row, cells trimmed and unbackticked.
type docRow []string

// moduleNames is the closed set of owners an action row may name (design D3).
// A row whose module is empty or outside this set fails the table test.
var moduleNames = map[string]bool{
	"conversations": true,
	"runtimes":      true,
	"signals":       true,
	"channels":      true,
	"coordination":  true,
	"wiring":        true,
	"foundation":    true,
}

func checkModule(t *testing.T, label, module string) {
	t.Helper()
	if module == "" || module == "—" {
		t.Errorf("%s: action row names no module", label)
		return
	}
	if !moduleNames[module] {
		t.Errorf("%s: module %q is not one of the manager's modules", label, module)
	}
}

// parseTable reads the markdown table whose header row starts with header,
// returning its data rows (the separator row skipped). It stops at the first
// line that is not a table row.
func parseTable(t *testing.T, doc, header string) []docRow {
	t.Helper()
	lines := strings.Split(doc, "\n")
	var rows []docRow
	inTable := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inTable {
			if strings.HasPrefix(trimmed, header) {
				inTable = true
			}
			continue
		}
		if !strings.HasPrefix(trimmed, "|") {
			break
		}
		cells := strings.Split(strings.Trim(trimmed, "|"), "|")
		row := make(docRow, 0, len(cells))
		for _, cell := range cells {
			row = append(row, strings.Trim(strings.TrimSpace(cell), "`"))
		}
		if strings.HasPrefix(strings.TrimSpace(strings.Trim(trimmed, "|")), "---") {
			continue // the separator row
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		t.Fatalf("action table %q not found or empty in %s", header, actionsDocPath())
	}
	return rows
}

func readActionsDoc(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(actionsDocPath())
	if err != nil {
		t.Fatalf("read action table: %v", err)
	}
	return string(data)
}

// TestActionTableRoutes compares every served route with the HTTP routes
// table, both directions, and checks each row's auth domain and each query
// row's named source.
func TestActionTableRoutes(t *testing.T) {
	doc := readActionsDoc(t)
	rows := parseTable(t, doc, "| Method | Path |")

	served := (&httpapi.Server{}).RouteTable()
	servedKeys := map[string]httpapi.RouteInfo{}
	for _, rt := range served {
		servedKeys[rt.Method+" "+rt.Pattern] = rt
	}

	docKeys := map[string]bool{}
	for _, row := range rows {
		if len(row) != 7 {
			t.Fatalf("route row wants 7 cells (Method, Path, Kind, Auth, Response, Reads/writes, Module): %v", row)
		}
		method, path, kind, auth, _, source, module := row[0], row[1], row[2], row[3], row[4], row[5], row[6]
		checkModule(t, method+" "+path, module)
		if method == "ANY" {
			method = "" // the catch-all registers for every method
		}
		key := method + " " + path
		docKeys[key] = true
		rt, ok := servedKeys[key]
		if !ok {
			t.Errorf("action table names %s %s, but the manager serves no such route", method, path)
			continue
		}
		if rt.Auth != auth {
			t.Errorf("%s %s: action table says auth %q, the route registers %q", method, path, auth, rt.Auth)
		}
		if kind == "query" && (source == "" || source == "—") {
			t.Errorf("%s %s: a query must name its read model or source of truth", method, path)
		}
	}
	for key := range servedKeys {
		if !docKeys[key] {
			t.Errorf("the manager serves %s, missing from docs/contracts/actions.md", key)
		}
	}
}

// TestActionTableReconcilers sets up every reconciler the manager registers
// (the same set cmd/manager/main.go wires) and compares the registration
// registry with the Reconcilers table, both directions.
func TestActionTableReconcilers(t *testing.T) {
	doc := readActionsDoc(t)
	rows := parseTable(t, doc, "| Controller | CRD kind |")

	mgr, err := ctrl.NewManager(testEnv.Config, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
		Controller:             ctrlconfig.Controller{SkipNameValidation: boolPtr(true)},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Registration only — the manager is never started, so the zero-value
	// dependencies below are never dereferenced by a reconcile pass.
	setups := []struct {
		name string
		fn   func(ctrl.Manager) error
	}{
		{"channeladapter", (&channelstrigger.Adapter{Commands: command.NewProcessor(nil)}).SetupWithManager},
		{"channel", (&channelstrigger.Channel{Reader: mgr.GetClient(), Commands: command.NewProcessor(nil)}).SetupWithManager},
		{"signaladapter", (&signalstrigger.Adapter{Commands: command.NewProcessor(nil)}).SetupWithManager},
		{"signalsource", (&signalstrigger.Source{Reader: mgr.GetClient(), Commands: command.NewProcessor(nil)}).SetupWithManager},
		{"pipeline", (&wiringtrigger.Pipeline{Reader: mgr.GetClient()}).SetupWithManager},
		{"agentcapability", (&wiringtrigger.AgentCapability{Reader: mgr.GetClient()}).SetupWithManager},
		{"coordinator", (&coordinationtrigger.Coordinator{Reader: mgr.GetClient(), Commands: command.NewProcessor(nil)}).SetupWithManager},
		{"conversation", (&conversationstrigger.Conversation{Commands: command.NewProcessor(nil), Concurrency: 1}).SetupWithManager},
		{"signal", (&signalstrigger.Signal{Commands: command.NewProcessor(nil), Namespace: ns}).SetupWithManager},
		{"iconsync", func(m ctrl.Manager) error { return iconsync.SetupControllers(m, nil) }},
	}
	for _, s := range setups {
		if err := s.fn(mgr); err != nil {
			t.Fatalf("set up %s: %v", s.name, err)
		}
	}

	docKeys := map[string]string{} // controller name -> kind
	for _, row := range rows {
		if len(row) != 6 {
			t.Fatalf("reconciler row wants 6 cells (Controller, Kind, Trigger, Leader-gated, Changes, Module): %v", row)
		}
		checkModule(t, "reconciler "+row[0], row[5])
		docKeys[row[0]] = row[1]
	}
	for _, info := range reconcilers.Registered() {
		kind, ok := docKeys[info.Name]
		if !ok {
			t.Errorf("reconciler %q is registered, missing from docs/contracts/actions.md", info.Name)
			continue
		}
		if kind != info.Kind {
			t.Errorf("reconciler %q: action table says kind %q, registration says %q", info.Name, kind, info.Kind)
		}
		delete(docKeys, info.Name)
	}
	for name := range docKeys {
		t.Errorf("action table names reconciler %q, but nothing registers it", name)
	}
}

// TestActionTableSweepsAndQueues requires every sweep, timer, runnable and
// queue-message row to name its owning module (design D3). These tables are
// not compared with a registration registry — the module column is the claim
// the move honours, and an empty or unknown module fails the build.
func TestActionTableSweepsAndQueues(t *testing.T) {
	doc := readActionsDoc(t)
	for _, tc := range []struct {
		header string
		label  string
	}{
		{"| Name | Trigger |", "sweep/runnable"},
		{"| Queue | Delivery |", "queue"},
	} {
		rows := parseTable(t, doc, tc.header)
		for _, row := range rows {
			if len(row) < 2 {
				t.Fatalf("%s row wants a name and a module: %v", tc.label, row)
			}
			checkModule(t, tc.label+" "+row[0], row[len(row)-1])
		}
	}
}
