package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// internal/runtimehost is a copy of runtimes/host/go, made by its sync.sh.
// The library has no go.mod of its own, so each consumer holds a copy and
// this test is what keeps the copy from drifting.
func TestVendoredRuntimeHostMatchesItsSource(t *testing.T) {
	src := filepath.Join("..", "..", "runtimes", "host", "go")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("no source tree beside this module (%v), as in an image build", err)
	}
	want := goFiles(t, src)
	got := goFiles(t, filepath.Join("internal", "runtimehost"))
	if len(want) == 0 {
		t.Fatal("runtimes/host/go holds no Go files")
	}
	for name, body := range want {
		vendored, ok := got[name]
		switch {
		case !ok:
			t.Errorf("%s is missing from internal/runtimehost, run runtimes/host/go/sync.sh", name)
		case !bytes.Equal(body, vendored):
			t.Errorf("%s differs from runtimes/host/go, run runtimes/host/go/sync.sh", name)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("%s exists only in internal/runtimehost, run runtimes/host/go/sync.sh", name)
		}
	}
}

func goFiles(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string][]byte, len(paths))
	for _, p := range paths {
		body, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		files[filepath.Base(p)] = body
	}
	return files
}
