package components

import (
	"io/fs"
	"testing"
	"testing/fstest"

	assets "github.com/christiannarbon/ois/components"
	"github.com/christiannarbon/ois/internal/spec"
)

// missingAssets lists, for each named component, a missing embedded directory or tier file.
func missingAssets(fsys fs.FS, names []string) []string {
	var out []string
	for _, name := range names {
		if info, err := fs.Stat(fsys, name); err != nil || !info.IsDir() {
			out = append(out, "component \""+name+"\": no embedded "+name+"/ directory — add it to //go:embed in components/embed.go")
			continue
		}
		for _, tier := range []string{spec.TierDev, spec.TierProduction} {
			if _, err := fs.Stat(fsys, name+"/tiers/"+tier+".yaml"); err != nil {
				out = append(out, "component \""+name+"\" is missing components/"+name+"/tiers/"+tier+".yaml")
			}
		}
	}
	return out
}

// Every registered component ships its assets, including both tier files, in the binary.
// Fails when a new component directory is missing from the //go:embed line in
// components/embed.go.
func TestEveryComponentHasAssets(t *testing.T) {
	var names []string
	for _, c := range All() {
		names = append(names, c.Name())
	}
	for _, msg := range missingAssets(assets.FS, names) {
		t.Error(msg)
	}
}

func TestMissingAssets(t *testing.T) {
	fsys := fstest.MapFS{
		"test-ok/tiers/dev.yaml":        {},
		"test-ok/tiers/production.yaml": {},
		"test-half/tiers/dev.yaml":      {},
		"test-none/values.yaml":         {},
	}
	got := missingAssets(fsys, []string{"test-ok", "test-half", "test-none", "test-gone"})
	want := []string{
		`component "test-half" is missing components/test-half/tiers/production.yaml`,
		`component "test-none" is missing components/test-none/tiers/dev.yaml`,
		`component "test-none" is missing components/test-none/tiers/production.yaml`,
		`component "test-gone": no embedded test-gone/ directory — add it to //go:embed in components/embed.go`,
	}
	if len(got) != len(want) {
		t.Fatalf("got %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %q\nwant %q", got[i], want[i])
		}
	}
}
