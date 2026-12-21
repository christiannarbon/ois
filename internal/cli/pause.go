package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/christiannarbon/ois/internal/cluster"
	"github.com/christiannarbon/ois/internal/components"
	"github.com/christiannarbon/ois/internal/spec"
)

func newPauseCommand(g *GlobalOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "pause [component...]",
		Short: "Scale components to zero, keeping their data (all enabled ones by default)",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPauseResume(cmd.Context(), g, args, false)
		},
	}
}

func newResumeCommand(g *GlobalOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "resume [component...]",
		Short: "Scale paused components back to the replicas they had",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPauseResume(cmd.Context(), g, args, true)
		},
	}
}

// runPauseResume pauses consumers before their dependencies and resumes dependencies first.
func runPauseResume(ctx context.Context, g *GlobalOptions, names []string, resume bool) error {
	verb, icon, past, act := "pause", "⏸", "paused", components.Pause
	if resume {
		verb, icon, past, act = "resume", "▶", "resumed", components.Resume
	}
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
		fmt.Fprintf(g.Stdout, "no enabled components to %s\n", verb)
		return nil
	}
	if !resume {
		slices.Reverse(cs)
	}
	p := r.Profile
	if p.Target != spec.TargetMinikube {
		var list []string
		for _, c := range cs {
			list = append(list, c.Name())
		}
		prompt := fmt.Sprintf("%s %s in context %q (profile %s)?", strings.ToUpper(verb[:1])+verb[1:], strings.Join(list, ", "), p.Context, p.Name)
		if err := confirm(g, g.input(), prompt, verb+" components on a non-minikube cluster"); err != nil {
			return err
		}
	}
	t, err := cluster.RequireContext(ctx, g.Runner(), r.Project, p)
	if err != nil {
		return err
	}
	runner, dir := g.Runner(), stateDir(r, "deploy")
	for _, c := range cs {
		files, err := c.Render(rc)
		if err != nil {
			return fmt.Errorf("%s %s: %w", verb, c.Name(), err)
		}
		n, err := act(ctx, c, components.NewDeployer(runner, t, rc, c, files, dir, g.Stdout))
		if err != nil {
			return fmt.Errorf("%s %s: %w", verb, c.Name(), err)
		}
		if _, custom := c.(components.Pauser); custom {
			fmt.Fprintf(g.Stdout, "%s %s %s\n", icon, c.Name(), past)
		} else {
			fmt.Fprintf(g.Stdout, "%s %s %s (%s)\n", icon, c.Name(), past, plural(n, "workload"))
		}
	}
	return nil
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}
