package core

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The Kubernetes source is read-only BY CONSTRUCTION: what a module receives
// has Get, List and Watch and nothing else, so a write is not a call that is
// refused at run time but one that does not compile. The Role is the second
// lock, not the first.
func TestSourceMethodSetIsGetListWatch(t *testing.T) {
	typ := reflect.TypeOf((*Source)(nil)).Elem()
	got := make([]string, 0, typ.NumMethod())
	for i := range typ.NumMethod() {
		got = append(got, typ.Method(i).Name)
	}
	slices.Sort(got)
	if want := []string{"Get", "List", "Watch"}; !slices.Equal(got, want) {
		t.Fatalf("Source method set = %v, want %v", got, want)
	}
}

// The concrete client may not offer a write either: its EXPORTED methods are the
// same three, so a caller holding the concrete type is no wider than one
// holding the interface.
func TestKubeExportedMethodsAreGetListWatch(t *testing.T) {
	typ := reflect.TypeOf(&Kube{})
	got := make([]string, 0, typ.NumMethod())
	for i := range typ.NumMethod() {
		got = append(got, typ.Method(i).Name)
	}
	slices.Sort(got)
	if want := []string{"Get", "List", "Watch"}; !slices.Equal(got, want) {
		t.Fatalf("*Kube exported methods = %v, want %v", got, want)
	}
}

// compileGuard type-checks a snippet as if a module's source wrote it.
func compileGuard(t *testing.T, body string) error {
	t.Helper()
	src := "package probe\nimport \"context\"\nimport \"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core\"\n" +
		"var _ context.Context\nfunc probe(s core.Source) {\n" + body + "\n}\n"
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "probe.go", src, 0)
	if err != nil {
		t.Fatalf("probe does not parse: %v", err)
	}
	conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
	_, err = conf.Check("probe", fset, []*ast.File{f}, nil)
	return err
}

func TestAWriteCallDoesNotCompile(t *testing.T) {
	if err := compileGuard(t, "_, _, _ = s.List(context.Background(), \"pods\")"); err != nil {
		t.Skipf("the type checker cannot load the package here, so the negative below would prove nothing: %v", err)
	}
	for _, call := range []string{
		`s.Create(context.Background(), "pods", nil)`,
		`s.Update(context.Background(), "pods", nil)`,
		`s.Patch(context.Background(), "pods", "x", nil)`,
		`s.Delete(context.Background(), "pods", "x")`,
	} {
		err := compileGuard(t, call)
		if err == nil || !strings.Contains(err.Error(), "has no field or method") {
			t.Errorf("%s compiled or failed for another reason: %v", call, err)
		}
	}
}
