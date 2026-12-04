// Package componenttest holds test helpers for components. Import it only from _test.go
// files: its -update flag would otherwise become a flag of the ois binary. It must not
// import internal/components, whose tests import it.
package componenttest

import (
	"bytes"
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// update is set with: go test ./... -update
var update = flag.Bool("update", false, "rewrite golden files")

// AssertGolden compares content with testdata/<dir>/<path>.golden (relative to the
// calling test's package). With -update it rewrites the file instead.
func AssertGolden(t testing.TB, dir, path string, content []byte) {
	t.Helper()
	golden := filepath.Join("testdata", dir, filepath.FromSlash(path)+".golden")
	if *update {
		if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, content, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(golden)
	if errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s is missing — run: go test ./... -update", golden)
	}
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(content, want) {
		return
	}
	line, got, exp := firstDiff(content, want)
	t.Errorf("%s differs at line %d:\n  got:  %q\n  want: %q\nrun go test ./... -update and review the diff",
		golden, line, got, exp)
}

// firstDiff returns the 1-based number of the first differing line and both lines. A side
// that has run out of lines shows "<end of file>"; when only the final newline differs,
// that is what the two sides say.
func firstDiff(got, want []byte) (int, string, string) {
	g := strings.Split(strings.TrimSuffix(string(got), "\n"), "\n")
	w := strings.Split(strings.TrimSuffix(string(want), "\n"), "\n")
	for i := 0; i < max(len(g), len(w)); i++ {
		gl, wl := "<end of file>", "<end of file>"
		if i < len(g) {
			gl = g[i]
		}
		if i < len(w) {
			wl = w[i]
		}
		if gl != wl {
			return i + 1, gl, wl
		}
	}
	return len(g), newline(got), newline(want)
}

func newline(b []byte) string {
	if bytes.HasSuffix(b, []byte("\n")) {
		return "<newline at end of file>"
	}
	return "<no newline at end of file>"
}
