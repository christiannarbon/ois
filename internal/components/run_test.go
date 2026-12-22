package components

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/christiannarbon/ois/internal/spec"
)

func TestSelect(t *testing.T) {
	g := testRegistry(t, "test-kafka:test-storage", "test-storage", "test-trino!:test-storage", "test-flink:test-kafka")
	r := &spec.Resolved{}
	cases := []struct {
		args    []string
		want    []string
		wantErr string
	}{
		{nil, []string{"test-storage", "test-kafka", "test-flink"}, ""},
		{[]string{"test-flink", "test-storage"}, []string{"test-storage", "test-flink"}, ""},
		{[]string{"test-kafka", "test-kafka"}, []string{"test-kafka"}, ""},
		{[]string{"test-trino"}, nil, `component "test-trino" is not enabled in ois.yaml (enabled: test-storage, test-kafka, test-flink)`},
		{[]string{"test-kafka", "nope"}, nil, `unknown component "nope" (enabled: test-storage, test-kafka, test-flink)`},
	}
	for _, tc := range cases {
		got, err := g.selectFor(r, tc.args)
		if tc.wantErr != "" {
			if err == nil || err.Error() != tc.wantErr {
				t.Fatalf("%v: err %v, want %q", tc.args, err, tc.wantErr)
			}
			continue
		}
		if err != nil || !slices.Equal(names(got), tc.want) {
			t.Fatalf("%v: got %q, %v; want %q", tc.args, names(got), err, tc.want)
		}
	}
	if _, err := testRegistry(t, "test-a!").selectFor(r, []string{"test-b"}); err == nil ||
		err.Error() != `unknown component "test-b" (enabled: none)` {
		t.Fatalf("err %v", err)
	}
	if _, err := g.selectFor(r, []string{"storage"}); err == nil ||
		!strings.HasPrefix(err.Error(), `component "storage" is not available in this build yet`) {
		t.Fatalf("err %v", err)
	}
}

// renderer renders the given files.
type renderer struct {
	fake
	files []File
	err   error
}

func (c *renderer) Render(RenderContext) ([]File, error) { return c.files, c.err }

func TestRenderAll(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "test-a", "old.yaml")
	other := filepath.Join(dir, "test-other", "keep.yaml")
	marker := filepath.Join(dir, "test-a", RenderMarker)
	for _, p := range []string{stale, other, marker} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a := &renderer{fake: fake{name: "test-a"}, files: []File{
		{Path: "test-a/values.yaml", Content: []byte("a: 1\n")},
		{Path: "test-a/sql/init.sql", Content: []byte("select 1;\n")},
	}}
	b := &renderer{fake: fake{name: "test-b"}, files: []File{{Path: "test-b/values.yaml", Content: []byte("b: 1\n")}}}
	got, err := RenderAll(RenderContext{}, []Component{a, b}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got["test-a"]) != 2 || len(got["test-b"]) != 1 {
		t.Fatalf("got %v", got)
	}
	for p, want := range map[string]string{"test-a/values.yaml": "a: 1\n", "test-a/sql/init.sql": "select 1;\n", "test-b/values.yaml": "b: 1\n"} {
		if b, err := os.ReadFile(filepath.Join(dir, p)); err != nil || string(b) != want {
			t.Fatalf("%s: %q, %v", p, b, err)
		}
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale file kept: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("unselected component's files removed: %v", err)
	}
}

func TestRenderAllRejectsBadPaths(t *testing.T) {
	for _, p := range []string{
		"/etc/passwd",
		"test-a/../test-b/values.yaml",
		"../values.yaml",
		"test-b/values.yaml",
		"values.yaml",
		"test-a/",
		"test-a//values.yaml",
		"test-a/./values.yaml",
		`test-a\values.yaml`,
		"test-a/" + RenderMarker,
	} {
		dir := t.TempDir()
		c := &renderer{fake: fake{name: "test-a"}, files: []File{{Path: p}}}
		_, err := RenderAll(RenderContext{}, []Component{c}, dir)
		if err == nil || !strings.HasPrefix(err.Error(), "render test-a: file ") {
			t.Fatalf("%q: err %v", p, err)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Fatalf("%q: wrote %v", p, entries)
		}
	}
	c := &renderer{fake: fake{name: "test-a"}, files: []File{{Path: "test-a/x"}, {Path: "test-a/x"}}}
	if _, err := RenderAll(RenderContext{}, []Component{c}, t.TempDir()); err == nil || !strings.Contains(err.Error(), "rendered twice") {
		t.Fatalf("duplicate: err %v", err)
	}
}

func TestRenderAllWritesNothingOnError(t *testing.T) {
	dir := t.TempDir()
	a := &renderer{fake: fake{name: "test-a"}, files: []File{{Path: "test-a/values.yaml"}}}
	b := &renderer{fake: fake{name: "test-b"}, err: errors.New("boom")}
	if _, err := RenderAll(RenderContext{}, []Component{a, b}, dir); err == nil || err.Error() != "render test-b: boom" {
		t.Fatalf("err %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("wrote %v", entries)
	}
}

// A folder ois did not write is never deleted; an empty one or one with the marker is.
func TestRenderAllRefusesForeignFolder(t *testing.T) {
	dir := t.TempDir()
	mine := filepath.Join(dir, "test-b", "mine.txt")
	if err := os.MkdirAll(filepath.Dir(mine), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mine, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "test-a"), 0o755); err != nil {
		t.Fatal(err)
	}
	a := &renderer{fake: fake{name: "test-a"}, files: []File{{Path: "test-a/values.yaml"}}}
	b := &renderer{fake: fake{name: "test-b"}, files: []File{{Path: "test-b/values.yaml"}}}
	_, err := RenderAll(RenderContext{}, []Component{a, b}, dir)
	want := "refusing to replace " + filepath.Join(dir, "test-b") + ": ois did not write it (no .ois-render in it); choose another output directory"
	if err == nil || err.Error() != want {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(mine); err != nil {
		t.Fatalf("user file removed: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "test-a")); len(entries) != 0 {
		t.Fatalf("wrote test-a before refusing: %v", entries)
	}
	// After a render, the folder carries the marker and can be replaced again.
	if _, err := RenderAll(RenderContext{}, []Component{a}, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "test-a", RenderMarker)); err != nil {
		t.Fatalf("no marker: %v", err)
	}
	if _, err := RenderAll(RenderContext{}, []Component{a}, dir); err != nil {
		t.Fatalf("second render: %v", err)
	}
}
