package components

import (
	"io/fs"
	"testing"

	assets "github.com/christiannarbon/ois/components"
)

// Every registered component ships its assets in the binary. Fails when a new component
// directory is missing from the //go:embed line in components/embed.go.
func TestEveryComponentHasAssets(t *testing.T) {
	for _, c := range All() {
		info, err := fs.Stat(assets.FS, c.Name())
		if err != nil || !info.IsDir() {
			t.Errorf("component %q: no embedded %s/ directory — add it to //go:embed in components/embed.go", c.Name(), c.Name())
		}
	}
}
