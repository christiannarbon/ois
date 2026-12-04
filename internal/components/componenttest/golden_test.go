package componenttest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFirstDiff(t *testing.T) {
	cases := []struct {
		name, got, want string
		line            int
		gl, wl          string
	}{
		{"middle line", "a\nb\nc\n", "a\nx\nc\n", 2, "b", "x"},
		{"got is longer", "a\nb\n", "a\n", 2, "b", "<end of file>"},
		{"want is longer", "a", "a\nb", 2, "<end of file>", "b"},
		{"first line", "x", "y", 1, "x", "y"},
		{"final newline only", "a\nb", "a\nb\n", 2, "<no newline at end of file>", "<newline at end of file>"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			line, gl, wl := firstDiff([]byte(c.got), []byte(c.want))
			if line != c.line || gl != c.gl || wl != c.wl {
				t.Fatalf("got (%d, %q, %q)", line, gl, wl)
			}
		})
	}
}

func TestAssertGolden(t *testing.T) {
	t.Chdir(t.TempDir())
	content := []byte("kind: ConfigMap\n")

	*update = true
	AssertGolden(t, "test-store", "test-store/cm.yaml", content)
	*update = false
	b, err := os.ReadFile(filepath.Join("testdata", "test-store", "test-store", "cm.yaml.golden"))
	if err != nil || string(b) != string(content) {
		t.Fatalf("written %q, err %v", b, err)
	}

	AssertGolden(t, "test-store", "test-store/cm.yaml", content)

	ft := &recorder{TB: t}
	AssertGolden(ft, "test-store", "test-store/cm.yaml", []byte("kind: Secret\n"))
	if !ft.failed {
		t.Fatal("a mismatch passed")
	}
}

// recorder turns Errorf into a flag so a failing comparison can be tested.
type recorder struct {
	testing.TB
	failed bool
}

func (r *recorder) Errorf(string, ...any) { r.failed = true }
func (r *recorder) Helper()               {}
