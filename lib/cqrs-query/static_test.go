package query

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The query module never reaches the command machinery (design D5). A query
// is a synchronous read: no task, no transport, no async delivery. This guard
// is the module-graph fact stated as a test — nothing here may import
// cqrs-command or any subpackage.
const commandModulePrefix = "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"

func TestNothingHereImportsTheCommandModule(t *testing.T) {
	found, err := findCommandImports(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 {
		t.Fatalf("the query module must never depend on cqrs-command:\n  %s", strings.Join(found, "\n  "))
	}
}

func findCommandImports(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return fmt.Errorf("parsing %s: %w", rel, err)
		}
		for _, imp := range file.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			if p == commandModulePrefix || strings.HasPrefix(p, commandModulePrefix+"/") {
				out = append(out, fmt.Sprintf("%s imports %s", rel, p))
			}
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}
