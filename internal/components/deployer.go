package components

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/christiannarbon/ois/internal/cluster"
	"github.com/christiannarbon/ois/internal/creds"
	"github.com/christiannarbon/ois/internal/execx"
	"github.com/christiannarbon/ois/internal/helm"
	"github.com/christiannarbon/ois/internal/kube"
	"github.com/christiannarbon/ois/internal/spec"
)

type deployer struct {
	kube  *kube.Client
	helm  *helm.Client
	creds *creds.Store
	rc    RenderContext
	files []File
	dir   string
	out   io.Writer
	name  string
}

// NewDeployer builds the Deployer for one component. dir holds the rendered files
// (written by the caller); out receives Log lines prefixed with "[<component>] ".
func NewDeployer(r execx.Runner, t cluster.Target, rc RenderContext,
	c Component, files []File, dir string, out io.Writer) Deployer {
	k := kube.New(r, t)
	return &deployer{
		kube:  k,
		helm:  helm.New(r, t),
		creds: &creds.Store{Kube: k},
		rc:    rc,
		files: files,
		dir:   dir,
		out:   out,
		name:  c.Name(),
	}
}

func (d *deployer) Kube() *kube.Client            { return d.kube }
func (d *deployer) Helm() *helm.Client            { return d.helm }
func (d *deployer) Creds() *creds.Store           { return d.creds }
func (d *deployer) Context() RenderContext        { return d.rc }
func (d *deployer) Spec() *spec.Resolved          { return d.rc.Spec }
func (d *deployer) Profile() spec.ResolvedProfile { return d.rc.Profile }
func (d *deployer) Namespace(base string) string  { return d.rc.Namespace(base) }
func (d *deployer) Versions() map[string]string   { return d.rc.Versions }
func (d *deployer) Files() []File                 { return d.files }
func (d *deployer) FilePath(f File) string        { return filepath.Join(d.dir, filepath.FromSlash(f.Path)) }

func (d *deployer) HelmValuesFiles() []string {
	var out []string
	for _, f := range d.files {
		if f.Kind == KindHelmValues {
			out = append(out, d.FilePath(f))
		}
	}
	return out
}

func (d *deployer) Log(format string, args ...any) {
	fmt.Fprintf(d.out, "[%s] %s\n", d.name, fmt.Sprintf(format, args...))
}
