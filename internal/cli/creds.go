package cli

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/christiannarbon/ois/internal/components"
	"github.com/christiannarbon/ois/internal/creds"
	"github.com/christiannarbon/ois/internal/kube"
)

func newCredsCommand(g *GlobalOptions) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "creds <component>",
		Short: "Print a component's credentials (the only command that shows secret values)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCreds(cmd.Context(), g, args[0], asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `print {"<label>": {"<key>": "<value>"}} for scripts`)
	return cmd
}

type credSet struct {
	label, ns, name string
	keys            []string
	values          map[string]string
}

func runCreds(ctx context.Context, g *GlobalOptions, name string, asJSON bool) error {
	r, t, err := g.Target(ctx)
	if err != nil {
		return err
	}
	rc, err := renderContext(r)
	if err != nil {
		return err
	}
	cs, err := components.Select(r, []string{name})
	if err != nil {
		return err
	}
	store := &creds.Store{Kube: kube.New(g.Runner(), t)}
	var sets []credSet
	for _, sp := range cs[0].RequiredSecrets(rc) {
		if !sp.Show {
			continue
		}
		ns := rc.Namespace(sp.Namespace)
		data, err := store.Get(ctx, ns, sp.Name)
		if err != nil {
			return err
		}
		for _, key := range sp.Keys {
			if _, ok := data[key]; !ok {
				return fmt.Errorf("Secret %s/%s has no key %q", ns, sp.Name, key)
			}
		}
		sets = append(sets, credSet{label: sp.Label, ns: ns, name: sp.Name, keys: sp.Keys, values: data})
	}
	if len(sets) == 0 {
		return fmt.Errorf("component %q has no credentials", name)
	}
	if asJSON {
		out := map[string]map[string]string{}
		for _, s := range sets {
			m := map[string]string{}
			for _, key := range s.keys {
				m[key] = s.values[key]
			}
			out[s.label] = m
		}
		b, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(g.Stdout, string(b))
		return nil
	}
	for _, s := range sets {
		fmt.Fprintf(g.Stdout, "%s  [%s/%s]\n", s.label, s.ns, s.name)
		w := 0
		for _, key := range s.keys {
			w = max(w, len(key))
		}
		for _, key := range s.keys {
			fmt.Fprintf(g.Stdout, "  %-*s  %s\n", w, key, s.values[key])
		}
	}
	return nil
}
