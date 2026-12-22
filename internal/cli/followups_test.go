package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/christiannarbon/ois/internal/execx"
)

func TestDeployRefusesForeignNamespace(t *testing.T) {
	c := newCompTest(t)
	fakeState.disabled["fake2"] = true
	c.f.On("kubectl --context lake-admin get namespace lake-fake -o json",
		execx.Result{Stdout: []byte(`{"metadata": {"name": "lake-fake", "labels": {"team": "shop"}}}`)}, nil)
	code, _, errOut := c.run("deploy", "--profile", "lake", "--yes")
	want := "✗ fake failed: namespace \"lake-fake\" exists but was not created by ois\n" +
		"set a namespace_prefix for profile lake so ois uses namespaces of its own\n"
	if code != ExitError || errOut != want {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	if len(fakeState.deployed) != 0 {
		t.Fatalf("deployed %v", fakeState.deployed)
	}
	for _, l := range c.kubectlCalls() {
		if strings.HasPrefix(l, "apply ") {
			t.Fatalf("applied into a foreign namespace: %s", l)
		}
	}
}

// Deploying a paused component starts its workloads again; deploy scales them back down.
func TestDeployKeepsPausedComponentPaused(t *testing.T) {
	c := newCompTest(t)
	fakeState.disabled["fake2"] = true
	c.secret("ois-comptest", "fake", "ois-fake-credentials", map[string]string{"user": "admin", "password": "pw"})
	c.owned("ois-comptest", "fake", pausedDeploy)
	fakeState.onDeploy = func(string) {
		// helm put the chart's replicas back; the annotation stayed.
		c.owned("ois-comptest", "fake", `{"kind": "Deployment", "metadata": {"name": "web", "annotations": {"ois/paused-replicas": "2"}}, "spec": {"replicas": 1}}`)
	}
	code, out, errOut := c.run("deploy")
	if code != ExitOK {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	want := []string{
		"kubectl --context ois-comptest -n fake annotate deployment/web ois/paused-replicas=1 --overwrite",
		"kubectl --context ois-comptest -n fake scale deployment/web --replicas=0",
	}
	if got := c.scaleCalls(); !slices.Equal(got, want) {
		t.Fatalf("calls\n%s", strings.Join(got, "\n"))
	}
	if !strings.Contains(out, "note: fake is paused and stays paused — run \"ois resume fake\" to start it\n") {
		t.Fatalf("stdout %q", out)
	}
	if slices.Contains(c.kubectlCalls(), "apply Namespace fake") {
		t.Fatal("relabelled an existing namespace")
	}
}

// A dry run cannot read Secrets, so copies are noted instead of failing; it renders into
// its own folder and never asks, even for a kubernetes profile.
func TestDeployDryRun(t *testing.T) {
	c := newCompTest(t)
	last := filepath.Join(c.dir, ".ois", "deploy", "lake", "fake", "values.yaml")
	if err := os.MkdirAll(filepath.Dir(last), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(last, []byte("last real deploy\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	g := &GlobalOptions{Stdout: &out, Stderr: &errBuf}
	root := newRootCommand(g)
	root.SetArgs([]string{"deploy", "--dry-run", "--profile", "lake"})
	code := run(root, &errBuf)
	if code != ExitOK {
		t.Fatalf("code %d\nstdout %s\nstderr %s", code, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), "note: dry run cannot read Secrets; lake-fake2/ois-fake2-fake would be copied from lake-fake/ois-fake-credentials\n") {
		t.Fatalf("stdout %s", out.String())
	}
	if b, _ := os.ReadFile(last); string(b) != "last real deploy\n" {
		t.Fatalf("dry run overwrote the last deploy's files: %q", b)
	}
	if _, err := os.Stat(filepath.Join(c.dir, ".ois", "dry-run", "lake", "fake2", "config.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(c.dir, ".ois", "lake.lock")); !os.IsNotExist(err) {
		t.Fatalf("dry run took the lock: %v", err)
	}
}

func TestPauseDryRunNeverAsks(t *testing.T) {
	c := newCompTest(t)
	code, _, errOut := c.run("pause", "--profile", "lake", "--dry-run")
	if code != ExitOK {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
}

func TestDeployWhileLocked(t *testing.T) {
	c := newCompTest(t)
	fakeState.disabled["fake2"] = true
	if err := os.MkdirAll(filepath.Join(c.dir, ".ois"), 0o755); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockFile(filepath.Join(c.dir, ".ois", "dev.lock"))
	if err != nil {
		t.Fatal(err)
	}
	code, _, errOut := c.run("deploy")
	if code != ExitError || errOut != "error: another ois command is changing profile dev (lock .ois/dev.lock); wait for it to finish\n" {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	if len(fakeState.deployed) != 0 {
		t.Fatalf("deployed %v", fakeState.deployed)
	}
	unlock()
	if code, _, errOut := c.run("deploy"); code != ExitOK {
		t.Fatalf("after unlock: code %d stderr %q", code, errOut)
	}
}
