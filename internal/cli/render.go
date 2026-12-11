package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	assets "github.com/christiannarbon/ois/components"
	"github.com/christiannarbon/ois/internal/components"
	"github.com/christiannarbon/ois/internal/spec"
)

func newRenderCommand(g *GlobalOptions) *cobra.Command {
	var outDir string
	cmd := &cobra.Command{
		Use:   "render [component...]",
		Short: "Write the files deploy would apply, without touching a cluster",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRender(g, args, outDir)
		},
	}
	cmd.Flags().StringVarP(&outDir, "output", "o", "", "output directory (default: <project>/.ois/render/<profile>)")
	return cmd
}

func runRender(g *GlobalOptions, names []string, outDir string) error {
	r, err := g.Resolve()
	if err != nil {
		return err
	}
	rc, err := renderContext(r)
	if err != nil {
		return err
	}
	cs, err := components.Select(r, names)
	if err != nil {
		return err
	}
	if len(cs) == 0 {
		fmt.Fprintln(g.Stdout, "no enabled components to render")
		return nil
	}
	if outDir == "" {
		outDir = stateDir(r, "render")
	}
	files, err := components.RenderAll(rc, cs, outDir)
	if err != nil {
		return err
	}
	for _, c := range cs {
		for _, f := range files[c.Name()] {
			fmt.Fprintln(g.Stdout, relPath(filepath.Join(outDir, filepath.FromSlash(f.Path))))
		}
	}
	return nil
}

func renderContext(r *spec.Resolved) (components.RenderContext, error) {
	versions, err := assets.Versions()
	if err != nil {
		return components.RenderContext{}, err
	}
	return components.NewRenderContext(r, versions), nil
}

// stateDir is <project dir>/.ois/<kind>/<profile>, where render and deploy write files.
func stateDir(r *spec.Resolved, kind string) string {
	return filepath.Join(r.Dir, ".ois", kind, r.Profile.Name)
}

// relPath shows p relative to the working directory when that is shorter.
func relPath(p string) string {
	cwd, err := os.Getwd()
	if err != nil {
		return p
	}
	rel, err := filepath.Rel(cwd, p)
	if err != nil || len(rel) >= len(p) {
		return p
	}
	return rel
}
