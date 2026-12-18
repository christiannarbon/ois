package components

import (
	"testing"

	"github.com/christiannarbon/ois/internal/spec"
)

func TestCheckSupported(t *testing.T) {
	rc := RenderContext{Profile: spec.ResolvedProfile{
		Name:     "prod",
		Secrets:  spec.SecretsExisting,
		External: spec.External{Storage: &spec.ExternalStorage{}},
	}}
	want := "profile \"prod\" uses features this version of ois cannot deploy yet:\n" +
		"  - external storage\n" +
		"  - secrets: existing\n" +
		"run \"ois render --profile prod\" to inspect what would be applied"
	if err := CheckSupported(rc); err == nil || err.Error() != want {
		t.Fatalf("err %v\nwant\n%s", err, want)
	}
	if err := CheckSupported(testRenderContext(t, tierSpec, spec.TierDev, nil)); err != nil {
		t.Fatalf("dev profile: %v", err)
	}
}
