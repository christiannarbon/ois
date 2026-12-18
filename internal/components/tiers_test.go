package components

import (
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/christiannarbon/ois/internal/cluster"
	"github.com/christiannarbon/ois/internal/render"
)

const tierSpec = "apiVersion: ois/v1alpha1\nproject: demo\ncomponents: {storage: {}}\n"

var tierFS = fstest.MapFS{
	"test-chart/values.yaml": {Data: []byte("image: {tag: x}\n")},
	"test-chart/tiers/dev.yaml": {Data: []byte(`# laptop budget
helm:
  resources:
    requests: {cpu: 50m, memory: 128Mi}
    limits: {memory: 192Mi}
manifests:
  db: {resources: {requests: {memory: 64Mi}}}
`)},
	"test-chart/tiers/production.yaml": {Data: []byte("helm:\n  replicas: 2\n")},
	"test-plain/tiers/dev.yaml":        {Data: []byte("manifests:\n  replicas: 1\n")},
	"test-plain/tiers/production.yaml": {Data: []byte("helm:\nmanifests: {replicas: 3}\n")},
	"test-empty/tiers/dev.yaml":        {Data: []byte("# nothing to size\n")},
	"test-bad/tiers/dev.yaml":          {Data: []byte("helm: {}\nvalues: {a: 1}\n")},
	"test-scalar/tiers/dev.yaml":       {Data: []byte("helm: 3\n")},
}

func useTierFS(t *testing.T) {
	t.Helper()
	old := assetFS
	assetFS = tierFS
	t.Cleanup(func() { assetFS = old })
}

func TestHelmValues(t *testing.T) {
	useTierFS(t)
	files, err := HelmValues(testRenderContext(t, tierSpec, "dev", nil), "test-chart")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Path != "test-chart/values.yaml" || files[1].Path != "test-chart/values-dev.yaml" {
		t.Fatalf("files %+v", files)
	}
	for _, f := range files {
		if f.Kind != KindHelmValues {
			t.Fatalf("%s kind %s", f.Path, f.Kind)
		}
	}
	want := "resources:\n  requests: {cpu: 50m, memory: 128Mi}\n  limits: {memory: 192Mi}\n"
	if string(files[1].Content) != want {
		t.Fatalf("values-dev.yaml\n%s\nwant\n%s", files[1].Content, want)
	}

	files, _ = HelmValues(testRenderContext(t, tierSpec, "production", nil), "test-chart")
	if files[1].Path != "test-chart/values-production.yaml" || string(files[1].Content) != "replicas: 2\n" {
		t.Fatalf("production %+v", files)
	}
}

func TestHelmValuesWithoutChart(t *testing.T) {
	useTierFS(t)
	rc := testRenderContext(t, tierSpec, "dev", nil)
	for name, want := range map[string]int{"test-plain": 0, "test-empty": 0} {
		files, err := HelmValues(rc, name)
		if err != nil || len(files) != want {
			t.Fatalf("%s: %+v, %v", name, files, err)
		}
	}
}

func TestHelmValuesErrors(t *testing.T) {
	useTierFS(t)
	rc := testRenderContext(t, tierSpec, "production", nil)
	for name, want := range map[string]string{
		"test-empty":  `component "test-empty" has no tier file components/test-empty/tiers/production.yaml`,
		"test-absent": `component "test-absent" has no tier file components/test-absent/tiers/production.yaml`,
	} {
		if _, err := HelmValues(rc, name); err == nil || err.Error() != want {
			t.Fatalf("%s: err %v", name, err)
		}
	}
	dev := testRenderContext(t, tierSpec, "dev", nil)
	for name, want := range map[string]string{
		"test-bad":    `components/test-bad/tiers/dev.yaml:2: unknown key "values" (want helm or manifests)`,
		"test-scalar": `components/test-scalar/tiers/dev.yaml:1: helm: want a mapping`,
	} {
		if _, err := HelmValues(dev, name); err == nil || err.Error() != want {
			t.Fatalf("%s: err %v", name, err)
		}
	}
}

func TestTierValues(t *testing.T) {
	useTierFS(t)
	rc := testRenderContext(t, tierSpec, "dev", nil)
	got, err := TierValues(rc, "test-chart")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["db"] == nil {
		t.Fatalf("got %v", got)
	}
	if got, err := TierValues(rc, "test-empty"); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty: %v, %v", got, err)
	}
	prod := testRenderContext(t, tierSpec, "production", nil)
	if got, err := TierValues(prod, "test-plain"); err != nil || got["replicas"] != 3 {
		t.Fatalf("production: %v, %v", got, err)
	}
	if _, err := TierValues(prod, "test-empty"); err == nil || !strings.Contains(err.Error(), "has no tier file") {
		t.Fatalf("missing tier file: %v", err)
	}
}

// tiered renders the way a real component does: static and tier values, spec values last,
// and a manifest sized from the tier's manifests: subtree.
type tiered struct{ fake }

const dbTemplate = `apiVersion: apps/v1
kind: StatefulSet
metadata:
  name: db
  namespace: {{ .Namespace }}
  labels: {{ labels .Project "test-chart" | toYAMLInline }}
spec:
  template:
    spec:
      containers:
        - name: db
          resources: {{- .Tier.db.resources | toYAML | nindent 12 }}
`

func (c *tiered) Render(rc RenderContext) ([]File, error) {
	files, err := HelmValues(rc, "test-chart")
	if err != nil {
		return nil, err
	}
	files = append(files, File{Path: "test-chart/values-spec.yaml", Kind: KindHelmValues,
		Content: []byte("image: {tag: " + rc.Versions["TEST_TAG"] + "}\n")})
	tier, err := TierValues(rc, "test-chart")
	if err != nil {
		return nil, err
	}
	if _, ok := tier["db"]; !ok {
		tier["db"] = map[string]any{"resources": map[string]any{}}
	}
	db, err := render.Execute("db", dbTemplate, map[string]any{
		"Namespace": rc.Namespace("test-chart"), "Project": rc.Spec.Project, "Tier": tier,
	})
	if err != nil {
		return nil, err
	}
	return append(files, File{Path: "test-chart/db.yaml", Kind: KindManifest, Content: db}), nil
}

func TestGoldenTiers(t *testing.T) {
	useTierFS(t)
	assertGoldenTiers(t, &tiered{fake{name: "test-chart"}}, tierSpec, map[string]string{"TEST_TAG": "1.2.3"})
}

func TestHelmValuesFiles(t *testing.T) {
	useTierFS(t)
	c := &tiered{fake{name: "test-chart"}}
	rc := testRenderContext(t, tierSpec, "dev", map[string]string{"TEST_TAG": "1"})
	files, err := c.Render(rc)
	if err != nil {
		t.Fatal(err)
	}
	d := NewDeployer(nil, cluster.Target{}, rc, c, files, "/work", nil)
	var want []string
	for _, name := range []string{"values.yaml", "values-dev.yaml", "values-spec.yaml"} {
		want = append(want, filepath.Join("/work", "test-chart", name))
	}
	if got := d.HelmValuesFiles(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %q", got)
	}
}
