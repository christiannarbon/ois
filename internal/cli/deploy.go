package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/christiannarbon/ois/internal/cluster"
	"github.com/christiannarbon/ois/internal/components"
	"github.com/christiannarbon/ois/internal/creds"
	"github.com/christiannarbon/ois/internal/execx"
	"github.com/christiannarbon/ois/internal/kube"
	"github.com/christiannarbon/ois/internal/spec"
)

func newDeployCommand(g *GlobalOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "deploy [component...]",
		Short: "Render and install the enabled components in dependency order",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDeploy(cmd.Context(), g, args)
		},
	}
}

func runDeploy(ctx context.Context, g *GlobalOptions, names []string) error {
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
	p := r.Profile
	fmt.Fprintf(g.Stdout, "▶ profile %s → context %s (target %s, tier %s)\n", p.Name, p.Context, p.Target, p.Tier)
	if err := components.CheckSupported(rc); err != nil {
		return err
	}
	if len(cs) == 0 {
		fmt.Fprintln(g.Stdout, "no enabled components to deploy")
		return nil
	}
	if p.Target != spec.TargetMinikube {
		var list []string
		for _, c := range cs {
			list = append(list, c.Name())
		}
		prompt := fmt.Sprintf("Deploy %s to context %q (profile %s)?", strings.Join(list, ", "), p.Context, p.Name)
		if err := confirm(g, g.input(), prompt, "deploy to a non-minikube cluster"); err != nil {
			return err
		}
	}
	t, err := cluster.RequireContext(ctx, g.Runner(), r.Project, p)
	if err != nil {
		return err
	}
	dir := stateDir(r, "deploy")
	files, err := components.RenderAll(rc, cs, dir)
	if err != nil {
		return err
	}
	if len(names) > 0 {
		writeSkippedDeps(g, r, cs)
	}
	d := &deployRun{g: g, runner: g.Runner(), target: t, rc: rc, dir: dir}
	d.kube = kube.New(d.runner, t)
	d.store = &creds.Store{Kube: d.kube}
	for _, c := range cs {
		fmt.Fprintf(g.Stdout, "▶ deploying %s (namespace %s)\n", c.Name(), rc.Namespace(c.BaseNamespace()))
		start := time.Now()
		if err := d.deploy(ctx, c, files[c.Name()]); err != nil {
			fmt.Fprintf(g.Stderr, "✗ %s failed: %v\n", c.Name(), err)
			fmt.Fprintf(g.Stderr, "inspect rendered files in %s%c\n", relPath(filepath.Join(dir, c.Name())), filepath.Separator)
			return errSilent
		}
		fmt.Fprintf(g.Stdout, "✓ %s deployed (%s)\n", c.Name(), time.Since(start).Round(time.Second))
	}
	fmt.Fprintln(g.Stdout, `run "ois status" to check health`)
	return nil
}

type deployRun struct {
	g      *GlobalOptions
	runner execx.Runner
	target cluster.Target
	rc     components.RenderContext
	kube   *kube.Client
	store  *creds.Store
	dir    string
}

func (d *deployRun) deploy(ctx context.Context, c components.Component, files []components.File) error {
	ns := d.rc.Namespace(c.BaseNamespace())
	if err := d.kube.EnsureNamespace(ctx, ns); err != nil {
		return err
	}
	if err := d.ensureSecrets(ctx, ns, c.RequiredSecrets(d.rc)); err != nil {
		return err
	}
	return c.Deploy(ctx, components.NewDeployer(d.runner, d.target, d.rc, c, files, d.dir, d.g.Stdout))
}

// ensureSecrets creates or completes generated Secrets in order, so a CopyFrom source made
// earlier exists. With secrets: existing it only checks, and lists everything missing.
func (d *deployRun) ensureSecrets(ctx context.Context, componentNS string, specs []components.SecretSpec) error {
	if d.rc.Profile.Secrets == spec.SecretsExisting {
		var missing []string
		for _, sp := range specs {
			ns := d.rc.Namespace(sp.Namespace)
			keys, err := d.store.Check(ctx, ns, sp)
			if err != nil {
				return err
			}
			if len(keys) > 0 {
				missing = append(missing, fmt.Sprintf("  %s/%s: %s", ns, sp.Name, strings.Join(keys, ", ")))
			}
		}
		if len(missing) == 0 {
			return nil
		}
		if d.g.DryRun {
			fmt.Fprintln(d.g.Stdout, "note: dry run cannot read Secrets; deploy needs these to exist:\n"+strings.Join(missing, "\n"))
			return nil
		}
		return fmt.Errorf("secrets: existing — create these Secrets first:\n%s", strings.Join(missing, "\n"))
	}
	ensured := []string{componentNS}
	for _, sp := range specs {
		ns := d.rc.Namespace(sp.Namespace)
		if !slices.Contains(ensured, ns) {
			if err := d.kube.EnsureNamespace(ctx, ns); err != nil {
				return err
			}
			ensured = append(ensured, ns)
		}
		if _, err := d.store.Ensure(ctx, ns, sp, d.rc.Namespace); err != nil {
			return err
		}
	}
	return nil
}

// writeSkippedDeps notes enabled dependencies of the named components that are not
// being deployed with them.
func writeSkippedDeps(g *GlobalOptions, r *spec.Resolved, cs []components.Component) {
	selected := map[string]bool{}
	for _, c := range cs {
		selected[c.Name()] = true
	}
	enabled, err := components.Enabled(r)
	if err != nil {
		return
	}
	for _, dep := range enabled {
		var users []string
		for _, c := range cs {
			if slices.Contains(c.DependsOn(), dep.Name()) {
				users = append(users, c.Name())
			}
		}
		if len(users) > 0 && !selected[dep.Name()] {
			fmt.Fprintf(g.Stdout, "note: %s is a dependency of %s and was not redeployed\n", dep.Name(), strings.Join(users, ", "))
		}
	}
}
