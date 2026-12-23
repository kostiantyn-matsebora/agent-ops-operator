package command

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The command module is stdlib-only. The NATS client library belongs to the
// cqrs-command-nats extension, a SEPARATE module — nothing here may import
// it. This guard is the command module's half of the containment the
// manager's internal/state guard keeps for its own nats backend.
const natsGoImportPrefix = "github.com/nats-io/nats.go"

func TestNothingHereImportsTheNatsClientLibrary(t *testing.T) {
	found, err := findNatsGoImports(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 {
		t.Fatalf("the command module is stdlib-only; only cqrs-command-nats may import %s:\n  %s",
			natsGoImportPrefix, strings.Join(found, "\n  "))
	}
}

// findNatsGoImports walks every .go file under root (test files included)
// and reports each file that imports natsGoImportPrefix or a subpackage.
func findNatsGoImports(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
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
			if p == natsGoImportPrefix || strings.HasPrefix(p, natsGoImportPrefix+"/") {
				out = append(out, fmt.Sprintf("%s imports %s", rel, p))
			}
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

// The check must actually fire on a leaked import and ignore an unrelated one.
func TestStaticCheckGuardsTheNatsClientLibraryImport(t *testing.T) {
	root := t.TempDir()
	write := func(rel, src string) {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("bad.go", "package command\nimport \""+natsGoImportPrefix+"\"\nvar _ = nats.ErrInvalidArg\n")
	write("memory/bad_test.go", "package memory\nimport \""+natsGoImportPrefix+"/jetstream\"\nvar _ = jetstream.ErrKeyNotFound\n")
	write("ok_other.go", "package command\nimport \"github.com/nats-io/nuid\"\nvar _ = nuid.Next\n")

	found, err := findNatsGoImports(root)
	if err != nil {
		t.Fatal(err)
	}
	files := make([]string, 0, len(found))
	for _, v := range found {
		files = append(files, strings.SplitN(v, " ", 2)[0])
	}
	sort.Strings(files)
	want := []string{"bad.go", "memory/bad_test.go"}
	if strings.Join(files, ",") != strings.Join(want, ",") {
		t.Fatalf("flagged %v, want %v (the unrelated nuid import must not be)", files, want)
	}
}
