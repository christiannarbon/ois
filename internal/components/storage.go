package components

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/christiannarbon/ois/internal/spec"
)

const awsCLIPlaceholder = "__" + "AWSCLI_IMAGE" + "__"

// Storage is RustFS, the S3-compatible object store every other component writes to.
type Storage struct{}

func init() { Register(&Storage{}) }

func (*Storage) Name() string                               { return "storage" }
func (*Storage) BaseNamespace() string                      { return "storage" }
func (*Storage) DependsOn() []string                        { return nil }
func (*Storage) Enabled(r *spec.Resolved) bool              { return r.Components.Storage != nil }
func (*Storage) RequiredSecrets(RenderContext) []SecretSpec { return nil }

// Render returns the Helm values, the stable Service and the buckets Job.
func (s *Storage) Render(rc RenderContext) ([]File, error) {
	files, err := HelmValues(rc, "storage")
	if err != nil {
		return nil, err
	}
	image := rc.Versions["AWSCLI_IMAGE"]
	if image == "" {
		return nil, errors.New("AWSCLI_IMAGE is not pinned in versions.env")
	}
	ns := rc.Namespace(s.BaseNamespace())
	for _, name := range []string{"service.yaml", "buckets-job.yaml"} {
		b, err := fs.ReadFile(assetFS, "storage/"+name)
		if err != nil {
			return nil, err
		}
		// The manifests name the base namespace so the Epic 01 scripts can apply them as is.
		if b, err = replaceOnce(b, "\n  namespace: storage\n", "\n  namespace: "+ns+"\n"); err != nil {
			return nil, fmt.Errorf("storage/%s: %w", name, err)
		}
		if name == "buckets-job.yaml" {
			if b, err = replaceOnce(b, `"http://rustfs.storage.svc.cluster.local:9000"`, `"`+rc.Storage().Endpoint+`"`); err != nil {
				return nil, fmt.Errorf("storage/%s: %w", name, err)
			}
			if b, err = replaceOnce(b, "image: "+awsCLIPlaceholder+"\n", "image: "+image+"\n"); err != nil {
				return nil, fmt.Errorf("storage/%s: %w", name, err)
			}
		}
		if bytes.Contains(b, []byte(awsCLIPlaceholder)) {
			return nil, fmt.Errorf("storage/%s: %s is still present after rendering", name, awsCLIPlaceholder)
		}
		files = append(files, File{Path: "storage/" + name, Kind: KindManifest, Content: b})
	}
	return files, nil
}

func (*Storage) Deploy(context.Context, Deployer) error { return errors.New("not implemented") }

func (*Storage) Status(context.Context, Deployer) (Health, error) {
	return Health{}, errors.New("not implemented")
}

// replaceOnce replaces old with new and fails unless old occurs exactly once, so a manifest
// edit that moves the text breaks the render instead of shipping the base namespace.
func replaceOnce(b []byte, old, new string) ([]byte, error) {
	if n := bytes.Count(b, []byte(old)); n != 1 {
		return nil, fmt.Errorf("want %q exactly once, found %d", old, n)
	}
	return bytes.Replace(b, []byte(old), []byte(new), 1), nil
}
