package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/christiannarbon/ois/internal/cluster"
	"github.com/christiannarbon/ois/internal/components"
)

func newStatusCommand(g *GlobalOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the health of every enabled component (-v adds details)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runStatus(cmd.Context(), g)
		},
	}
}

type statusRow struct {
	name, namespace string
	health          components.Health
	paused          bool
}

func runStatus(ctx context.Context, g *GlobalOptions) error {
	r, rc, cs, err := loadComponents(g, nil)
	if err != nil {
		return err
	}
	t, err := cluster.RequireContext(ctx, g.Runner(), r.Project, r.Profile)
	if err != nil {
		return err
	}
	if len(cs) == 0 {
		fmt.Fprintln(g.Stdout, "no enabled components")
		return nil
	}
	dir := stateDir(r, "deploy")
	runner := g.Runner()
	rows := make([]statusRow, 0, len(cs))
	allReady := true
	for _, c := range cs {
		row := statusRow{name: c.Name(), namespace: rc.Namespace(c.BaseNamespace())}
		files, err := c.Render(rc)
		if err == nil {
			d := components.NewDeployer(runner, t, rc, c, files, dir, g.Stderr)
			if row.paused, err = components.IsPaused(ctx, c, d); err == nil && !row.paused {
				row.health, err = c.Status(ctx, d)
			}
		}
		if err != nil {
			row.paused, row.health = false, components.Health{Summary: err.Error()}
		}
		if row.paused {
			row.health = components.Health{Summary: fmt.Sprintf("paused — run \"ois resume %s\"", c.Name())}
		}
		allReady = allReady && (row.paused || row.health.Ready)
		rows = append(rows, row)
	}
	writeStatus(g.Stdout, rows, g.Verbose)
	if !allReady {
		return &ExitCodeError{Code: ExitError}
	}
	return nil
}

func writeStatus(w io.Writer, rows []statusRow, details bool) {
	nameW, nsW, readyW := len("COMPONENT"), len("NAMESPACE"), len("READY")
	for _, r := range rows {
		nameW, nsW = max(nameW, len(r.name)), max(nsW, len(r.namespace))
		if r.paused {
			readyW = len("paused")
		}
	}
	line := func(name, ns, ready, summary string) {
		fmt.Fprintln(w, strings.TrimRight(fmt.Sprintf("%-*s  %-*s  %-*s  %s", nameW, name, nsW, ns, readyW, ready, summary), " "))
	}
	line("COMPONENT", "NAMESPACE", "READY", "SUMMARY")
	for _, r := range rows {
		ready := "no"
		switch {
		case r.paused:
			ready = "paused"
		case r.health.Ready:
			ready = "yes"
		}
		line(r.name, r.namespace, ready, firstLine(r.health.Summary))
		if details {
			for _, d := range r.health.Details {
				fmt.Fprintf(w, "    %s\n", d)
			}
		}
	}
}

func firstLine(s string) string {
	first, _, _ := strings.Cut(s, "\n")
	return first
}
