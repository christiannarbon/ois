package components

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/christiannarbon/ois/internal/spec"
)

// Select returns the enabled components to act on: all of them when names is empty,
// otherwise the named ones (each must be enabled — error otherwise) in install order.
func Select(r *spec.Resolved, names []string) ([]Component, error) {
	return defaultRegistry.selectFor(r, names)
}

func (g *registry) selectFor(r *spec.Resolved, names []string) ([]Component, error) {
	enabled, err := g.enabled(r)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return enabled, nil
	}
	var have []string
	for _, c := range enabled {
		have = append(have, c.Name())
	}
	list := "none"
	if len(have) > 0 {
		list = strings.Join(have, ", ")
	}
	for _, name := range names {
		if slices.Contains(have, name) {
			continue
		}
		if _, ok := g.byName[name]; ok {
			return nil, fmt.Errorf("component %q is not enabled in ois.yaml (enabled: %s)", name, list)
		}
		if slices.Contains(spec.ComponentNames, name) {
			return nil, fmt.Errorf("component %q is not available in this build yet (enabled: %s)", name, list)
		}
		return nil, fmt.Errorf("unknown component %q (enabled: %s)", name, list)
	}
	var out []Component
	for _, c := range enabled {
		if slices.Contains(names, c.Name()) {
			out = append(out, c)
		}
	}
	return out, nil
}

// RenderMarker is written into every component folder RenderAll fills. Only folders that
// carry it (or are empty) are ever replaced, so a user's own folder is never deleted.
const RenderMarker = ".ois-render"

// RenderAll renders the selected components and writes files under dir
// (dir/<component>/<file>). It replaces dir/<component>/ so stale files disappear, but
// refuses a folder it did not write. Returns files per component name.
func RenderAll(rc RenderContext, cs []Component, dir string) (map[string][]File, error) {
	out := make(map[string][]File, len(cs))
	for _, c := range cs {
		files, err := c.Render(rc)
		if err != nil {
			return nil, fmt.Errorf("render %s: %w", c.Name(), err)
		}
		seen := map[string]bool{}
		for _, f := range files {
			if err := checkPath(c.Name(), f.Path); err != nil {
				return nil, fmt.Errorf("render %s: %w", c.Name(), err)
			}
			if seen[f.Path] {
				return nil, fmt.Errorf("render %s: file %q rendered twice", c.Name(), f.Path)
			}
			seen[f.Path] = true
		}
		out[c.Name()] = files
	}
	for _, c := range cs {
		if err := checkReplaceable(filepath.Join(dir, c.Name())); err != nil {
			return nil, err
		}
	}
	for _, c := range cs {
		folder := filepath.Join(dir, c.Name())
		if err := os.RemoveAll(folder); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(folder, 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(folder, RenderMarker), []byte("written by ois; replaced on every render\n"), 0o644); err != nil {
			return nil, err
		}
		for _, f := range out[c.Name()] {
			p := filepath.Join(dir, filepath.FromSlash(f.Path))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return nil, err
			}
			if err := os.WriteFile(p, f.Content, 0o644); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// checkReplaceable allows a missing or empty folder, or one RenderAll wrote before.
func checkReplaceable(folder string) error {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(entries) == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(folder, RenderMarker)); err != nil {
		return fmt.Errorf("refusing to replace %s: ois did not write it (no %s in it); choose another output directory", folder, RenderMarker)
	}
	return nil
}

// checkPath accepts only clean, relative slash paths inside the component's folder.
func checkPath(component, p string) error {
	rest, ok := strings.CutPrefix(p, component+"/")
	switch {
	case path.IsAbs(p) || filepath.IsAbs(p) || strings.Contains(p, `\`):
		return fmt.Errorf("file %q: path must be relative, with forward slashes", p)
	case slices.Contains(strings.Split(p, "/"), ".."):
		return fmt.Errorf("file %q: path must not contain ..", p)
	case !ok || rest == "" || path.Clean(p) != p:
		return fmt.Errorf("file %q: path must be %s/<file>", p, component)
	case rest == RenderMarker:
		return fmt.Errorf("file %q: %s is reserved", p, RenderMarker)
	}
	return nil
}
