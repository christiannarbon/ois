package components

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/christiannarbon/ois/internal/creds"
	"github.com/christiannarbon/ois/internal/helm"
	"github.com/christiannarbon/ois/internal/spec"
)

const (
	awsCLIPlaceholder = "__" + "AWSCLI_IMAGE" + "__"
	rustfsSelector    = "app.kubernetes.io/name=rustfs,app.kubernetes.io/instance=rustfs"
	bucketsJob        = "ois-storage-buckets"
)

// Storage is RustFS, the S3-compatible object store every other component writes to.
type Storage struct{}

func init() { Register(&Storage{}) }

func (*Storage) Name() string                  { return "storage" }
func (*Storage) BaseNamespace() string         { return "storage" }
func (*Storage) DependsOn() []string           { return nil }
func (*Storage) Enabled(r *spec.Resolved) bool { return r.Components.Storage != nil }

// RequiredSecrets: the S3 credentials, generated once, and the same values under the key
// names the RustFS chart reads.
func (*Storage) RequiredSecrets(RenderContext) []SecretSpec {
	return []SecretSpec{
		{Label: "S3", Namespace: "storage", Name: creds.SecretName("storage"),
			Keys:     []string{"access-key", "secret-key"},
			Generate: map[string]int{"access-key": 20, "secret-key": 40}, Show: true},
		{Label: "RustFS root (chart)", Namespace: "storage", Name: "rustfs-root",
			Keys: []string{"RUSTFS_ACCESS_KEY", "RUSTFS_SECRET_KEY"},
			CopyFrom: &SecretRef{Namespace: "storage", Name: creds.SecretName("storage"),
				KeyMap: map[string]string{"RUSTFS_ACCESS_KEY": "access-key", "RUSTFS_SECRET_KEY": "secret-key"}}},
	}
}

func (*Storage) OpenTargets() []UIEndpoint {
	return []UIEndpoint{
		{Name: "console", Namespace: "storage", Service: "rustfs", Port: 9001, LocalPort: 9001, Scheme: "http", Path: "/"},
		{Name: "s3", Namespace: "storage", Service: "rustfs", Port: 9000, LocalPort: 9000, Scheme: "http", Path: "/"},
	}
}

// Render returns the Helm values (static, tier, pinned image tags), the stable Service and
// the buckets Job.
func (s *Storage) Render(rc RenderContext) ([]File, error) {
	files, err := HelmValues(rc, "storage")
	if err != nil {
		return nil, err
	}
	images, err := imageValues(rc.Versions)
	if err != nil {
		return nil, err
	}
	files = append(files, File{Path: "storage/values-images.yaml", Kind: KindHelmValues, Content: images})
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

// imageValues pins the RustFS and init image tags, so the chart defaults (busybox:stable)
// never decide them.
func imageValues(v map[string]string) ([]byte, error) {
	for _, key := range []string{"RUSTFS_APP_VERSION", "BUSYBOX_VERSION"} {
		if v[key] == "" {
			return nil, fmt.Errorf("%s is not pinned in versions.env", key)
		}
	}
	return fmt.Appendf(nil, "image:\n  rustfs:\n    tag: %q\n  initImage:\n    tag: %q\n",
		v["RUSTFS_APP_VERSION"], v["BUSYBOX_VERSION"]), nil
}

// Deploy installs the chart, waits for RustFS, applies the Service and runs the buckets
// Job. The Secrets exist already: ois deploy ensures RequiredSecrets first.
func (s *Storage) Deploy(ctx context.Context, d Deployer) error {
	ns := d.Namespace(s.BaseNamespace())
	service, err := renderedFile(d, "storage/service.yaml")
	if err != nil {
		return err
	}
	job, err := renderedFile(d, "storage/buckets-job.yaml")
	if err != nil {
		return err
	}
	// A dry run cannot read the Secret and goes on with empty values.
	c, _, err := d.Kube().GetSecret(ctx, ns, creds.SecretName("storage"))
	if err != nil {
		return fmt.Errorf("read storage credentials: %w", err)
	}
	access, secret := []byte(c["access-key"]), []byte(c["secret-key"])

	// RustFS reads its Secret only at start. A hash of the values on the pod template
	// makes helm roll the pod when they change; the values never reach the chart.
	podValues := d.FilePath(File{Path: "storage/values-credentials.yaml"})
	content := fmt.Appendf(nil, "podAnnotations:\n  ois/credentials-hash: %q\n", credentialsHash(access, secret))
	if err := os.WriteFile(podValues, content, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", podValues, err)
	}

	v := d.Versions()
	d.Log("installing rustfs chart %s", v["RUSTFS_CHART_VERSION"])
	err = d.Helm().UpgradeInstall(ctx, helm.Release{
		Name: "rustfs", Namespace: ns, Chart: "rustfs",
		Repo: v["RUSTFS_CHART_REPO"], Version: v["RUSTFS_CHART_VERSION"],
		ValuesFiles: append(d.HelmValuesFiles(), podValues), Wait: true, Timeout: 5 * time.Minute,
	})
	if err != nil {
		return fmt.Errorf("install rustfs chart: %w", err)
	}
	d.Log("waiting for rustfs")
	if err := d.Kube().RolloutStatus(ctx, ns, "deployment/rustfs", 180*time.Second); err != nil {
		return fmt.Errorf("wait for rustfs: %w", err)
	}
	d.Log("applying service rustfs")
	if err := d.Kube().Apply(ctx, service.Content); err != nil {
		return fmt.Errorf("apply rustfs service: %w", err)
	}
	d.Log("ensuring buckets")
	if err := d.Kube().RunSetupJob(ctx, ns, bucketsJob, job.Content, 180*time.Second, access, secret); err != nil {
		return fmt.Errorf("create buckets: %w", err)
	}
	return nil
}

func renderedFile(d Deployer, path string) (File, error) {
	for _, f := range d.Files() {
		if f.Path == path {
			return f, nil
		}
	}
	return File{}, fmt.Errorf("%s was not rendered", path)
}

func credentialsHash(access, secret []byte) string {
	h := sha256.New()
	h.Write(access)
	h.Write([]byte{0})
	h.Write(secret)
	return hex.EncodeToString(h.Sum(nil))
}

// Status checks the helm release, the RustFS pods and the buckets Job.
func (s *Storage) Status(ctx context.Context, d Deployer) (Health, error) {
	ns := d.Namespace(s.BaseNamespace())
	var summary, details []string
	ready := true

	status, found, err := d.Helm().Status(ctx, "rustfs", ns)
	if err != nil {
		return Health{}, err
	}
	switch {
	case !found:
		ready = false
		summary = append(summary, "release not installed")
		details = append(details, "helm release rustfs: not installed")
	case status != "deployed":
		ready = false
		summary = append(summary, "release "+status)
		details = append(details, "helm release rustfs: "+status)
	default:
		details = append(details, "helm release rustfs: deployed")
	}

	out, _, err := d.Kube().GetJSON(ctx, ns, "pods", "-l", rustfsSelector)
	if err != nil {
		return Health{}, err
	}
	up, total, err := readyPods(out)
	if err != nil {
		return Health{}, err
	}
	if up == 0 {
		ready = false
	}
	summary = append(summary, fmt.Sprintf("rustfs %d/%d ready", up, total))
	details = append(details, fmt.Sprintf("pods (%s): %d/%d ready", rustfsSelector, up, total))

	out, found, err = d.Kube().GetJSON(ctx, ns, "job", bucketsJob)
	if err != nil {
		return Health{}, err
	}
	succeeded, err := jobSucceeded(out)
	if err != nil {
		return Health{}, err
	}
	switch {
	case succeeded:
		summary = append(summary, "buckets ok")
		details = append(details, "job "+bucketsJob+": succeeded")
	case found:
		ready = false
		summary = append(summary, "buckets job not complete")
		details = append(details, "job "+bucketsJob+": not complete")
	default:
		ready = false
		summary = append(summary, "buckets not created")
		details = append(details, "job "+bucketsJob+": not found")
	}
	return Health{Ready: ready, Summary: strings.Join(summary, ", "), Details: details}, nil
}

// readyPods counts pods whose Ready condition is True. Empty input is no pods.
func readyPods(out []byte) (ready, total int, err error) {
	if len(out) == 0 {
		return 0, 0, nil
	}
	var list struct {
		Items []struct {
			Status struct {
				Conditions []struct{ Type, Status string } `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return 0, 0, fmt.Errorf("reading rustfs pods: %w", err)
	}
	for _, p := range list.Items {
		for _, c := range p.Status.Conditions {
			if c.Type == "Ready" && c.Status == "True" {
				ready++
			}
		}
	}
	return ready, len(list.Items), nil
}

func jobSucceeded(out []byte) (bool, error) {
	if len(out) == 0 {
		return false, nil
	}
	var job struct {
		Status struct {
			Succeeded int `json:"succeeded"`
		} `json:"status"`
	}
	if err := json.Unmarshal(out, &job); err != nil {
		return false, fmt.Errorf("reading job %s: %w", bucketsJob, err)
	}
	return job.Status.Succeeded >= 1, nil
}

// replaceOnce replaces old with new and fails unless old occurs exactly once, so a manifest
// edit that moves the text breaks the render instead of shipping the base namespace.
func replaceOnce(b []byte, old, new string) ([]byte, error) {
	if n := bytes.Count(b, []byte(old)); n != 1 {
		return nil, fmt.Errorf("want %q exactly once, found %d", old, n)
	}
	return bytes.Replace(b, []byte(old), []byte(new), 1), nil
}
