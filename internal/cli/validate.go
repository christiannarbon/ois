package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/christiannarbon/ois/internal/cluster"
	"github.com/christiannarbon/ois/internal/components"
	"github.com/christiannarbon/ois/internal/project"
	"github.com/christiannarbon/ois/internal/spec"
)

func newValidateCommand(g *GlobalOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "validate",
		Short: "Check ois.yaml and print what it resolves to",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := g.LoadSpec()
			if err != nil {
				writeError(g.Stderr, err)
				return errSilent
			}
			r, err := s.Resolve(g.Profile)
			if err != nil {
				writeError(g.Stderr, err)
				return errSilent
			}
			if err := writePlan(g.Stdout, r, s.ProfileNames()); err != nil {
				writeError(g.Stderr, err)
				return errSilent
			}
			return nil
		},
	}
}

// installOrder lists the enabled components in the order they are installed. Components
// this build does not implement yet follow, in canonical order, marked as such.
func installOrder(r *spec.Resolved) ([]string, error) {
	enabled, err := components.Enabled(r)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range enabled {
		out = append(out, c.Name())
	}
	for _, name := range spec.ComponentNames {
		if _, ok := components.Get(name); !ok && r.Enabled(name) {
			out = append(out, name+notAvailable)
		}
	}
	return out, nil
}

const notAvailable = " (not available yet)"

func writePlan(w io.Writer, r *spec.Resolved, profiles []string) error {
	samples := "none"
	if len(r.Samples) > 0 {
		samples = strings.Join(r.Samples, ", ")
	}
	order, err := installOrder(r)
	if err != nil {
		return err
	}
	for i, name := range order {
		if r.Profile.IsExternal(strings.TrimSuffix(name, notAvailable)) {
			order[i] = strings.TrimSuffix(name, notAvailable) + " (external)"
		}
	}
	p := r.Profile
	projectLine := fmt.Sprintf("%s  (cluster profile %s)", r.Project, project.ProfileName(r.Project))
	clusterLine := fmt.Sprintf("%s (%s)", r.Cluster.Size, cluster.SizeFor(r.Cluster))
	if p.Target == spec.TargetKubernetes {
		projectLine = r.Project
		clusterLine = fmt.Sprintf("existing (context %s)", p.Context)
	}
	_, err = fmt.Fprintf(w, `spec:        %s
project:     %s
cluster:     %s
profile:     %s  (target %s, context %s, tier %s)
profiles:    %s
components:  %s
streams:     %d
samples:     %s
✓ %s is valid
`, r.File, projectLine, clusterLine,
		p.Name, p.Target, p.Context, p.Tier, strings.Join(profiles, ", "),
		strings.Join(order, ", "), len(r.Streams), samples, filepath.Base(r.File))
	return err
}
