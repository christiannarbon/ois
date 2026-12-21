// Package components defines the contract every layer of the stack implements, the
// registry that orders them, and the Deployer handed to Deploy and Status. Each component
// lives in its own file and registers itself from init().
package components

import (
	"context"

	"github.com/christiannarbon/ois/internal/creds"
	"github.com/christiannarbon/ois/internal/helm"
	"github.com/christiannarbon/ois/internal/kube"
	"github.com/christiannarbon/ois/internal/spec"
)

// RenderContext is everything Render may read. Render must not touch the cluster,
// network, clock or randomness — its output is golden-tested.
type RenderContext struct {
	Spec     *spec.Resolved       // the spec merged for the active profile (spec.Resolve)
	Profile  spec.ResolvedProfile // name, target, tier, namespace prefix, secrets mode, images, external
	Versions map[string]string    // pinned values from components/versions.env
}

// Namespace applies the profile's namespace prefix to a base namespace ("storage").
// Every namespace a component renders or touches goes through this (or Deployer.Namespace).
func (rc RenderContext) Namespace(base string) string { return rc.Profile.Namespace(base) }

// Tier is "dev" or "production".
func (rc RenderContext) Tier() string { return rc.Profile.Tier }

// NewRenderContext builds the context for a resolved spec.
func NewRenderContext(r *spec.Resolved, versions map[string]string) RenderContext {
	return RenderContext{Spec: r, Profile: r.Profile, Versions: versions}
}

type FileKind string

const (
	KindHelmValues FileKind = "helm-values" // passed to helm with -f
	KindManifest   FileKind = "manifest"    // applied with kubectl apply
	KindOther      FileKind = "other"       // e.g. a SQL file mounted via a ConfigMap
)

// File is one rendered output.
type File struct {
	Path    string // "<component>/<name>", e.g. "storage/values.yaml"
	Kind    FileKind
	Content []byte
}

// Health is a component's status.
type Health struct {
	Ready   bool
	Summary string   // one line, e.g. "rustfs 1/1 ready, buckets ok"
	Details []string // shown with -v
}

// Deployer gives Deploy and Status access to the cluster.
type Deployer interface {
	Kube() *kube.Client
	Helm() *helm.Client
	Creds() *creds.Store
	Context() RenderContext // the same context Render received (endpoints, tier, ...)
	Spec() *spec.Resolved
	Profile() spec.ResolvedProfile
	Namespace(base string) string // == Profile().Namespace(base)
	Versions() map[string]string
	// Files returns this component's Render output; FilePath returns the absolute path
	// of a rendered file on disk (for helm -f).
	Files() []File
	FilePath(f File) string
	// HelmValuesFiles returns the absolute paths of this component's KindHelmValues files,
	// in Render order — pass them to helm.Release.ValuesFiles unchanged.
	HelmValuesFiles() []string
	// Log prints a progress line for this component.
	Log(format string, args ...any)
}

type Component interface {
	Name() string // matches components.<name> in ois.yaml
	// BaseNamespace is the namespace before the profile prefix ("storage"). Never use it
	// directly against the cluster: use rc.Namespace(BaseNamespace()) / d.Namespace.
	BaseNamespace() string
	DependsOn() []string // component names
	Enabled(r *spec.Resolved) bool
	// RequiredSecrets lists every Secret the component reads. With `secrets: generate`
	// ois creates them before Deploy (creds.Store.Ensure); with `secrets: existing` they
	// must already exist and ois only checks for them.
	RequiredSecrets(rc RenderContext) []SecretSpec
	Render(rc RenderContext) ([]File, error)
	Deploy(ctx context.Context, d Deployer) error // idempotent
	Status(ctx context.Context, d Deployer) (Health, error)
}

// SecretSpec is defined in internal/creds (creds cannot import this package).
type SecretSpec = creds.SecretSpec
type SecretRef = creds.SecretRef

// Pauser is implemented by components whose workloads are managed by an operator, or
// that need a custom order. Without it, ois scales the namespace's Deployments and
// StatefulSets.
type Pauser interface {
	Pause(ctx context.Context, d Deployer) error
	Resume(ctx context.Context, d Deployer) error
	Paused(ctx context.Context, d Deployer) (bool, error)
}

// PausedReplicasAnnotation records a workload's replica count while paused.
const PausedReplicasAnnotation = "ois/paused-replicas"

// UIEndpoint is something `ois open` can port-forward.
type UIEndpoint struct {
	Name      string // "console", "s3"; the first one is the default
	Namespace string // BASE namespace; `ois open` applies the profile prefix
	Service   string // service name, forwarded as svc/<Service>
	Port      int    // service port
	LocalPort int    // preferred local port
	Scheme    string // "http"
	Path      string // appended to the URL, e.g. "/"
}

// Opener is implemented by components with UIs or APIs (`ois open`).
type Opener interface {
	OpenTargets() []UIEndpoint
}
