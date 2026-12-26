//go:build conformance

package conformance

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

// signalImplementations is every signal adapter this suite runs, keyed by
// its module directory. The claim "every shipped signal adapter is under
// test" is checked against the repository below, never assumed.
var signalImplementations = map[string]func(*testing.T){
	"signals/alertmanager": TestSignalAlertmanagerConformance,
	"signals/cron":         TestSignalCronConformance,
	"signals/ha":           TestSignalHAConformance,
	"signals/k8s-events":   TestSignalK8sEventsConformance,
	"signals/pulse":        TestSignalPulseConformance,
	"signals/telegram":     TestSignalTelegramConformance,
}

// shippedSignalModules lists every directory under signals/ that ships an
// image, by .github/components.sh's own rule: it holds a go.mod or a
// Dockerfile, at any depth, node_modules excluded. A non-Go adapter ships
// from its Dockerfile alone, so a go.mod-only listing would miss it.
func shippedSignalModules(t *testing.T) []string {
	t.Helper()
	repo := repoRoot()
	root := filepath.Join(repo, "signals")
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		t.Fatalf("signals/ is not a directory at the repository root: %v", err)
	}
	seen := map[string]bool{}
	if err := filepath.WalkDir(root, collectShippingDirs(repo, seen)); err != nil {
		t.Fatalf("walking signals/: %v", err)
	}
	mods := make([]string, 0, len(seen))
	for m := range seen {
		mods = append(mods, m)
	}
	sort.Strings(mods)
	return mods
}

// collectShippingDirs records, repo-relative, each directory holding a go.mod
// or a Dockerfile, skipping node_modules.
func collectShippingDirs(repo string, seen map[string]bool) fs.WalkDirFunc {
	return func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == "node_modules":
			return filepath.SkipDir
		case d.IsDir() || !shipsAnImage(d.Name()):
			return nil
		}
		rel, err := filepath.Rel(repo, filepath.Dir(path))
		if err == nil {
			seen[filepath.ToSlash(rel)] = true
		}
		return err
	}
}

// shipsAnImage is components.sh's marker-file rule.
func shipsAnImage(name string) bool { return name == "go.mod" || name == "Dockerfile" }

func TestEverySignalAdapterModuleIsUnderTest(t *testing.T) {
	mods := shippedSignalModules(t)
	if len(mods) == 0 {
		t.Fatalf("no module found under signals/ — the listing, not the claim, is broken")
	}
	for _, m := range mods {
		if _, ok := signalImplementations[m]; !ok {
			t.Errorf("%s is a shipped signal adapter the conformance suite does not run — add its section and list it in signalImplementations", m)
		}
	}
}

func TestSignalImplementationListNamesNoMissingModule(t *testing.T) {
	present := map[string]bool{}
	for _, m := range shippedSignalModules(t) {
		present[m] = true
	}
	for m := range signalImplementations {
		if !present[m] {
			t.Errorf("signalImplementations lists %s, which is not a module under signals/", m)
		}
	}
}

// Mapping a new module to an existing adapter's test would satisfy the
// listing check while running nothing against the new binary.
func TestEachSignalModuleHasItsOwnConformanceTest(t *testing.T) {
	owner := map[uintptr]string{}
	for m, fn := range signalImplementations {
		if fn == nil {
			t.Errorf("signalImplementations lists %s with no test", m)
			continue
		}
		ptr := reflect.ValueOf(fn).Pointer()
		if prev, dup := owner[ptr]; dup {
			t.Errorf("%s and %s share one conformance test — each adapter binary needs its own", prev, m)
		}
		owner[ptr] = m
	}
}

// dualRoleImplementations is every binary that plays a channel adapter AND a
// signal adapter, keyed by its main package directory: the channel set and the
// signal set each run against it, under their own test. The console backend is
// the one today (console-modular-architecture, design D13).
var dualRoleImplementations = map[string]struct{ channel, signal func(*testing.T) }{
	consoleBackendDir: {channel: TestConsoleConformance, signal: TestSignalConsoleConformance},
}

// shippedDualRoleBinaries lists each platform component whose image is a
// backend (it carries a Dockerfile.backend), as the directory of its main
// package.
func shippedDualRoleBinaries(t *testing.T) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(repoRoot(), "platform", "*", "Dockerfile.backend"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range matches {
		rel, err := filepath.Rel(repoRoot(), filepath.Join(filepath.Dir(m), "cmd", "backend"))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, filepath.ToSlash(rel))
	}
	sort.Strings(out)
	return out
}

func TestEveryDualRoleBackendIsUnderTestInBothSets(t *testing.T) {
	bins := shippedDualRoleBinaries(t)
	if len(bins) == 0 {
		t.Fatalf("no platform/*/Dockerfile.backend found — the listing, not the claim, is broken")
	}
	for _, b := range bins {
		impl, ok := dualRoleImplementations[b]
		if !ok {
			t.Errorf("%s is a shipped backend the conformance suite does not run — list it in dualRoleImplementations", b)
			continue
		}
		if impl.channel == nil || impl.signal == nil {
			t.Errorf("%s must be listed with BOTH its channel test and its signal test", b)
			continue
		}
		if reflect.ValueOf(impl.channel).Pointer() == reflect.ValueOf(impl.signal).Pointer() {
			t.Errorf("%s runs one test for both roles — each role needs its own", b)
		}
	}
}

func TestDualRoleImplementationListNamesNoMissingBinary(t *testing.T) {
	present := map[string]bool{}
	for _, b := range shippedDualRoleBinaries(t) {
		present[b] = true
	}
	for b := range dualRoleImplementations {
		if !present[b] {
			t.Errorf("dualRoleImplementations lists %s, which is not a shipped backend under platform/", b)
		}
	}
}
