package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/christiannarbon/ois/internal/components"
	"github.com/christiannarbon/ois/internal/spec"
)

// loadComponents is the start every component command shares: resolve the active profile,
// build its render context and select the components named on the command line.
func loadComponents(g *GlobalOptions, names []string) (*spec.Resolved, components.RenderContext, []components.Component, error) {
	r, err := g.Resolve()
	if err != nil {
		return nil, components.RenderContext{}, nil, err
	}
	rc, err := renderContext(r)
	if err != nil {
		return nil, components.RenderContext{}, nil, err
	}
	cs, err := components.Select(r, names)
	if err != nil {
		return nil, components.RenderContext{}, nil, err
	}
	return r, rc, cs, nil
}

// confirmTarget asks before changing a non-minikube cluster. A dry run changes nothing,
// so it never asks.
func confirmTarget(g *GlobalOptions, p spec.ResolvedProfile, prompt, action string) error {
	if p.Target == spec.TargetMinikube || g.DryRun {
		return nil
	}
	return confirm(g, g.input(), prompt, action)
}

func componentNames(cs []components.Component) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Name())
	}
	return out
}

var errLocked = errors.New("locked")

// lockProfile keeps two ois commands from changing the same profile at once. The lock is
// released when the process exits, even if it crashes. A dry run takes no lock.
func lockProfile(g *GlobalOptions, r *spec.Resolved) (unlock func(), err error) {
	if g.DryRun {
		return func() {}, nil
	}
	dir := filepath.Join(r.Dir, ".ois")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, r.Profile.Name+".lock")
	unlock, err = lockFile(path)
	if errors.Is(err, errLocked) {
		return nil, fmt.Errorf("another ois command is changing profile %s (lock %s); wait for it to finish", r.Profile.Name, relPath(path))
	}
	return unlock, err
}
