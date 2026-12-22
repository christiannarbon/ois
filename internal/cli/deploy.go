package cli

import (
	"context"
	"errors"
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
	r, rc, cs, err := loadComponents(g, names)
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
	prompt := fmt.Sprintf("Deploy %s to context %q (profile %s)?", strings.Join(componentNames(cs), ", "), p.Context, p.Name)
	if err := confirmTarget(g, p, prompt, "deploy to a non-minikube cluster"); err != nil {
		return err
	}
	t, err := cluster.RequireContext(ctx, g.Runner(), r.Project, p)
	if err != nil {
		return err
	}
	unlock, err := lockProfile(g, r)
	if err != nil {
		return err
	}
	defer unlock()
	// A dry run renders into its own folder, so the files of the last real deploy stay.
	dir := stateDir(r, "deploy")
	if g.DryRun {
		dir = stateDir(r, "dry-run")
	}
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
			var foreign *kube.ForeignNamespaceError
			if errors.As(err, &foreign) {
				fmt.Fprintf(g.Stderr, "set a namespace_prefix for profile %s so ois uses namespaces of its own\n", p.Name)
			} else {
				fmt.Fprintf(g.Stderr, "inspect rendered files in %s%c\n", relPath(filepath.Join(dir, c.Name())), filepath.Separator)
			}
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

// deploy installs one component. A paused component stays paused: its workloads are
// scaled back to zero after Deploy, which would otherwise start them again.
func (d *deployRun) deploy(ctx context.Context, c components.Component, files []components.File) error {
	ns := d.rc.Namespace(c.BaseNamespace())
	if err := d.kube.EnsureNamespace(ctx, ns); err != nil {
		return err
	}
	if err := d.ensureSecrets(ctx, ns, c.RequiredSecrets(d.rc)); err != nil {
		return err
	}
	dep := components.NewDeployer(d.runner, d.target, d.rc, c, files, d.dir, d.g.Stdout)
	paused, err := components.IsPaused(ctx, c, dep)
	if err != nil {
		return err
	}
	if err := c.Deploy(ctx, dep); err != nil {
		return err
	}
	if !paused {
		return nil
	}
	if _, err := components.Pause(ctx, c, dep); err != nil {
		return fmt.Errorf("keeping %s paused: %w", c.Name(), err)
	}
	fmt.Fprintf(d.g.Stdout, "note: %s is paused and stays paused — run \"ois resume %s\" to start it\n", c.Name(), c.Name())
	return nil
}

// ensureSecrets creates or completes generated Secrets in order, so a CopyFrom source made
// earlier exists. With secrets: existing it only checks, and lists everything missing.
// A dry run cannot read Secrets, so it only notes the ones it would copy or expect.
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
		if d.g.DryRun && sp.ProvidedElsewhere() {
			fmt.Fprintf(d.g.Stdout, "note: dry run cannot read Secrets; %s/%s must be created by another component first\n", ns, sp.Name)
			continue
		}
		if d.g.DryRun && sp.CopyFrom != nil {
			fmt.Fprintf(d.g.Stdout, "note: dry run cannot read Secrets; %s/%s would be copied from %s/%s\n",
				ns, sp.Name, d.rc.Namespace(sp.CopyFrom.Namespace), sp.CopyFrom.Name)
			continue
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
