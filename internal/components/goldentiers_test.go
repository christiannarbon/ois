package components

import (
	"testing"

	"github.com/christiannarbon/ois/internal/components/componenttest"
	"github.com/christiannarbon/ois/internal/spec"
)

var tiers = []string{spec.TierDev, spec.TierProduction}

// assertGoldenTiers renders c for every tier ("dev", "production") against specYAML and
// compares each file with testdata/<component>/<tier>/<file.Path>.golden.
// The profile is "dev" with its Tier overridden, and no namespace prefix, so goldens do
// not depend on profile names.
func assertGoldenTiers(t *testing.T, c Component, specYAML string, versions map[string]string) {
	t.Helper()
	for _, tier := range tiers {
		files, err := c.Render(testRenderContext(t, specYAML, tier, versions))
		if err != nil {
			t.Fatalf("render %s (tier %s): %v", c.Name(), tier, err)
		}
		for _, f := range files {
			componenttest.AssertGolden(t, c.Name()+"/"+tier, f.Path, f.Content)
		}
	}
}

// testRenderContext builds a RenderContext for one tier (used by assertGoldenTiers and
// by tests that need a single render).
func testRenderContext(t *testing.T, specYAML, tier string, versions map[string]string) RenderContext {
	t.Helper()
	s, err := spec.Parse([]byte(specYAML), "ois.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	r, err := s.Resolve(spec.DefaultProfile)
	if err != nil {
		t.Fatal(err)
	}
	r.Profile.Tier, r.Profile.NamespacePrefix = tier, ""
	return NewRenderContext(r, versions)
}
