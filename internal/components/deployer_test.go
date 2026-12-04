package components

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/christiannarbon/ois/internal/cluster"
	"github.com/christiannarbon/ois/internal/execx"
	"github.com/christiannarbon/ois/internal/spec"
)

func TestDeployer(t *testing.T) {
	rc := renderContext(t, "prod")
	target := cluster.Target{Project: "demo", Profile: "prod", Kind: spec.TargetKubernetes, Context: "prod-admin"}
	files := []File{{Path: "test-store/values.yaml", Kind: KindHelmValues, Content: []byte("a: 1\n")}}
	var out bytes.Buffer
	f := &execx.Fake{}
	d := NewDeployer(f, target, rc, &fake{name: "test-store"}, files, "/work/render", &out)

	if d.Namespace("storage") != "lake-storage" || d.Profile().Name != "prod" || d.Spec() != rc.Spec ||
		d.Versions()["X"] != "1" || d.Context().Profile.Name != "prod" {
		t.Fatalf("context not carried")
	}
	if len(d.Files()) != 1 || d.FilePath(files[0]) != filepath.Join("/work/render", "test-store", "values.yaml") {
		t.Fatalf("files %v, path %s", d.Files(), d.FilePath(files[0]))
	}

	d.Log("installed %d of %d", 1, 2)
	if out.String() != "[test-store] installed 1 of 2\n" {
		t.Fatalf("log %q", out.String())
	}

	ctx := context.Background()
	_ = d.Kube().EnsureNamespace(ctx, d.Namespace("storage"))
	_, _, _ = d.Helm().Status(ctx, "rustfs", d.Namespace("storage"))
	_, _ = d.Creds().Check(ctx, d.Namespace("storage"), SecretSpec{Name: "s", Keys: []string{"k"}})
	for _, l := range f.CommandLines() {
		if !strings.Contains(l, "--context prod-admin") && !strings.Contains(l, "--kube-context prod-admin") {
			t.Errorf("not bound to the target context: %s", l)
		}
	}
	if len(f.Calls) != 3 {
		t.Fatalf("calls %q", f.CommandLines())
	}
}
