package components

import (
	"io/fs"
	"maps"
	"strings"
	"testing"
	"testing/fstest"

	"gopkg.in/yaml.v3"

	"github.com/christiannarbon/ois/internal/spec"
)

const storageSpec = "apiVersion: ois/v1alpha1\nproject: demo\ncomponents:\n  storage: {}\n"

// A fixed image, not the real versions.env, so goldens survive version bumps.
var storageVersions = map[string]string{
	"AWSCLI_IMAGE":       "amazon/aws-cli:2.0.0-test",
	"RUSTFS_APP_VERSION": "0.0.0-test",
	"BUSYBOX_VERSION":    "0.0.1-test",
}

func TestStorageRender(t *testing.T) {
	assertGoldenTiers(t, &Storage{}, storageSpec, storageVersions)

	for _, tier := range tiers {
		files, err := (&Storage{}).Render(testRenderContext(t, storageSpec, tier, storageVersions))
		if err != nil {
			t.Fatal(err)
		}
		want := []struct {
			path string
			kind FileKind
		}{
			{"storage/values.yaml", KindHelmValues},
			{"storage/values-" + tier + ".yaml", KindHelmValues},
			{"storage/values-images.yaml", KindHelmValues},
			{"storage/service.yaml", KindManifest},
			{"storage/buckets-job.yaml", KindManifest},
		}
		if len(files) != len(want) {
			t.Fatalf("tier %s: got %d files", tier, len(files))
		}
		for i, w := range want {
			if files[i].Path != w.path || files[i].Kind != w.kind {
				t.Errorf("tier %s: file %d is %s (%s), want %s (%s)", tier, i, files[i].Path, files[i].Kind, w.path, w.kind)
			}
		}
		job := string(files[4].Content)
		if !strings.Contains(job, "image: amazon/aws-cli:2.0.0-test\n") || strings.Contains(job, "__") {
			t.Errorf("tier %s: image not replaced:\n%s", tier, job)
		}
		if !strings.Contains(string(files[1].Content), "memory: 768Mi") {
			t.Errorf("tier %s: tier values have no RustFS resources:\n%s", tier, files[1].Content)
		}
		if strings.Contains(string(files[0].Content), "resources:") {
			t.Errorf("values.yaml still sets resources")
		}
	}
}

func TestStorageRenderNamespacePrefix(t *testing.T) {
	rc := testRenderContext(t, storageSpec, spec.TierDev, storageVersions)
	rc.Profile.NamespacePrefix = "lake-"
	files, err := (&Storage{}).Render(rc)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files[3:] {
		var m struct {
			Metadata struct{ Namespace string } `yaml:"metadata"`
		}
		if err := yaml.Unmarshal(f.Content, &m); err != nil {
			t.Fatal(err)
		}
		if m.Metadata.Namespace != "lake-storage" {
			t.Errorf("%s: namespace %q, want lake-storage", f.Path, m.Metadata.Namespace)
		}
		if strings.Contains(string(f.Content), ".storage.svc") || strings.Contains(string(f.Content), "namespace: storage\n") {
			t.Errorf("%s: base namespace left in:\n%s", f.Path, f.Content)
		}
	}
	if !strings.Contains(string(files[4].Content), `"http://rustfs.lake-storage.svc.cluster.local:9000"`) {
		t.Errorf("buckets Job endpoint not prefixed:\n%s", files[4].Content)
	}
}

func TestStorageRenderNeedsPinnedVersions(t *testing.T) {
	for _, key := range []string{"AWSCLI_IMAGE", "RUSTFS_APP_VERSION", "BUSYBOX_VERSION"} {
		for _, missing := range []bool{true, false} {
			v := maps.Clone(storageVersions)
			if missing {
				delete(v, key)
			} else {
				v[key] = ""
			}
			_, err := (&Storage{}).Render(testRenderContext(t, storageSpec, spec.TierDev, v))
			if want := key + " is not pinned in versions.env"; err == nil || err.Error() != want {
				t.Errorf("versions %v: got %v, want %q", v, err, want)
			}
		}
	}
}

func TestStorageRenderRefusesChangedManifests(t *testing.T) {
	real := assetFS
	t.Cleanup(func() { assetFS = real })
	base := fstest.MapFS{}
	for _, p := range []string{"storage/values.yaml", "storage/tiers/dev.yaml", "storage/service.yaml", "storage/buckets-job.yaml"} {
		b, err := fs.ReadFile(real, p)
		if err != nil {
			t.Fatal(err)
		}
		base[p] = &fstest.MapFile{Data: b}
	}
	cases := []struct{ name, file, old, new, want string }{
		{"renamed placeholder", "storage/buckets-job.yaml", "__AWSCLI_IMAGE__", "__AWS_CLI_IMAGE__", `want "image: __AWSCLI_IMAGE__\n" exactly once, found 0`},
		{"placeholder left elsewhere", "storage/service.yaml", "  type: ClusterIP\n", "  type: ClusterIP # __AWSCLI_IMAGE__\n", "storage/service.yaml: __AWSCLI_IMAGE__ is still present after rendering"},
		{"no namespace", "storage/service.yaml", "  namespace: storage\n", "", `storage/service.yaml: want "\n  namespace: storage\n" exactly once, found 0`},
		{"endpoint moved", "storage/buckets-job.yaml", "rustfs.storage.svc", "rustfs.storage.svc.", `want "\"http://rustfs.storage.svc.cluster.local:9000\"" exactly once, found 0`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fsys := fstest.MapFS{}
			for p, f := range base {
				fsys[p] = f
			}
			fsys[c.file] = &fstest.MapFile{Data: []byte(strings.Replace(string(base[c.file].Data), c.old, c.new, 1))}
			assetFS = fsys
			_, err := (&Storage{}).Render(testRenderContext(t, storageSpec, spec.TierDev, storageVersions))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
		})
	}
}
