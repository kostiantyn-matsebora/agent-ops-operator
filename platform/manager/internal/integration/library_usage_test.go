package integration

import (
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repoModulePrefix is the import path every module in this repository shares.
const repoModulePrefix = "github.com/kostiantyn-matsebora/agent-ops-operator/"

// componentModules lists the Go modules components.sh discovers — the same
// inventory the CI matrix tests, so the check walks exactly what ships.
func componentModules(t *testing.T, root string) []string {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not installed (components.sh needs it) — CI has it")
	}
	out, err := exec.CommandContext(context.Background(), filepath.Join(root, ".github", "components.sh"), "modules").Output()
	if err != nil {
		t.Fatalf("components.sh modules: %v", err)
	}
	var modules []string
	if err := json.Unmarshal(out, &modules); err != nil || len(modules) == 0 {
		t.Fatalf("components.sh modules must list the real modules: %v %s", err, out)
	}
	return modules
}

// importsOf parses every Go file of a module (tests included) and returns its
// import paths. Parsing, not grepping, so a path inside a comment or string
// cannot satisfy or trip the check.
func importsOf(t *testing.T, root, module string) []string {
	t.Helper()
	return collectImports(t, root, module, func(string) bool { return true })
}

// productionImportsOf is importsOf without the module's _test.go files.
func productionImportsOf(t *testing.T, root, module string) []string {
	t.Helper()
	return collectImports(t, root, module, func(p string) bool { return !strings.HasSuffix(p, "_test.go") })
}

func collectImports(t *testing.T, root, module string, includeFile func(path string) bool) []string {
	t.Helper()
	var imports []string
	dir := filepath.Join(root, module)
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(p, ".go") {
			return err
		}
		if !includeFile(p) {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		for _, imp := range f.Imports {
			imports = append(imports, strings.Trim(imp.Path.Value, `"`))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	return imports
}

// libraryExempt names the components with no manager-facing contract and no
// JSON/SSE/CQRS surface the library offers: a stdlib reverse proxy with domain
// hooks, a raw TCP forward proxy, and a git init container with no HTTP at all.
// Forcing a library import on them would be a dependency that does nothing.
var libraryExempt = map[string]string{
	"platform/context-sync":   "stdlib httputil.ReverseProxy plus restore/checkpoint hooks",
	"platform/egress-proxy":   "raw TCP forward proxy mediating egress, no auth or JSON",
	"platform/workspace-sync": "git init container, no HTTP server",
}

// Every shipped component reaches the manager through a shared library client
// or the generic CQRS/HTTP mechanics — never a hand-rolled client of its own.
// The library modules themselves are the library, and the three exempt
// components have no surface it covers. A component that drops its library
// import fails here.
func TestEveryComponentUsesTheLibrary(t *testing.T) {
	root := repoRoot()
	for _, m := range componentModules(t, root) {
		if strings.HasPrefix(m, "lib/") {
			continue // the library itself
		}
		if _, ok := libraryExempt[m]; ok {
			continue
		}
		uses := false
		for _, imp := range productionImportsOf(t, root, m) {
			if strings.HasPrefix(imp, repoModulePrefix+"lib/") {
				uses = true
				break
			}
		}
		if !uses {
			t.Errorf("%s imports no lib/ module — route its actions through the library", m)
		}
	}
}

// A component's internal packages are its own. No other component may import
// them — the wire contract is the boundary, not a shared internal type. The
// manager importing its own internal is fine; a signal adapter importing the
// manager's internal is the violation this catches, test files included.
func TestNoComponentImportsAnotherComponentsInternal(t *testing.T) {
	root := repoRoot()
	for _, m := range componentModules(t, root) {
		for _, imp := range importsOf(t, root, m) {
			if !strings.HasPrefix(imp, repoModulePrefix) || !strings.Contains(imp, "/internal/") {
				continue
			}
			rest := strings.TrimPrefix(imp, repoModulePrefix)
			owner, _, _ := strings.Cut(rest, "/internal/")
			if owner != m {
				t.Errorf("%s imports %s — another component's internal package", m, imp)
			}
		}
	}
}
