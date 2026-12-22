package cli

import (
	"io"
	"strings"
	"testing"

	"github.com/christiannarbon/ois/internal/execx"
)

// owned registers ns as an ois namespace of project comptest with the given workloads.
func (c *compTest) owned(ctx, ns, items string) {
	c.f.On("kubectl --context "+ctx+" get namespace "+ns+" -o json", execx.Result{Stdout: []byte(
		`{"metadata": {"labels": {"app.kubernetes.io/managed-by": "ois", "app.kubernetes.io/part-of": "comptest"}}}`)}, nil)
	c.f.On("kubectl --context "+ctx+" -n "+ns+" get deployment,statefulset -o json",
		execx.Result{Stdout: []byte(`{"items": [` + items + `]}`)}, nil)
}

func (c *compTest) scaleCalls() []string {
	var out []string
	for _, l := range c.f.CommandLines() {
		if strings.Contains(l, " scale ") || strings.Contains(l, " annotate ") {
			out = append(out, l)
		}
	}
	return out
}

const (
	runningDeploy = `{"kind": "Deployment", "metadata": {"name": "web"}, "spec": {"replicas": 2}}`
	pausedDeploy  = `{"kind": "Deployment", "metadata": {"name": "web", "annotations": {"ois/paused-replicas": "2"}}, "spec": {"replicas": 0}}`
)

func TestPauseReverseOrder(t *testing.T) {
	c := newCompTest(t)
	c.owned("ois-comptest", "fake", runningDeploy)
	c.owned("ois-comptest", "fake2", runningDeploy)
	code, out, errOut := c.run("pause")
	if code != ExitOK {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	if want := "⏸ fake2 paused (1 workload)\n⏸ fake paused (1 workload)\n"; out != want {
		t.Fatalf("stdout %q want %q", out, want)
	}
	want := []string{
		"kubectl --context ois-comptest -n fake2 annotate deployment/web ois/paused-replicas=2 --overwrite",
		"kubectl --context ois-comptest -n fake2 scale deployment/web --replicas=0",
		"kubectl --context ois-comptest -n fake annotate deployment/web ois/paused-replicas=2 --overwrite",
		"kubectl --context ois-comptest -n fake scale deployment/web --replicas=0",
	}
	if got := c.scaleCalls(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls\n%s", strings.Join(got, "\n"))
	}
	if c.f.CommandLines()[0] != compContexts {
		t.Fatalf("context guard not first: %v", c.f.CommandLines())
	}
}

func TestResumeInstallOrder(t *testing.T) {
	c := newCompTest(t)
	c.owned("ois-comptest", "fake", pausedDeploy)
	c.owned("ois-comptest", "fake2", pausedDeploy)
	code, out, errOut := c.run("resume")
	if code != ExitOK {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	if want := "▶ fake resumed (1 workload)\n▶ fake2 resumed (1 workload)\n"; out != want {
		t.Fatalf("stdout %q want %q", out, want)
	}
	want := []string{
		"kubectl --context ois-comptest -n fake scale deployment/web --replicas=2",
		"kubectl --context ois-comptest -n fake annotate deployment/web ois/paused-replicas-",
		"kubectl --context ois-comptest -n fake2 scale deployment/web --replicas=2",
		"kubectl --context ois-comptest -n fake2 annotate deployment/web ois/paused-replicas-",
	}
	if got := c.scaleCalls(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls\n%s", strings.Join(got, "\n"))
	}
}

func TestPauseTwiceIsNoOp(t *testing.T) {
	c := newCompTest(t)
	c.owned("ois-comptest", "fake", pausedDeploy)
	code, out, _ := c.run("pause", "fake")
	if code != ExitOK || out != "⏸ fake paused (0 workloads)\n" || len(c.scaleCalls()) != 0 {
		t.Fatalf("code %d stdout %q calls %v", code, out, c.scaleCalls())
	}
}

func TestPauseRefusesForeignNamespace(t *testing.T) {
	c := newCompTest(t)
	c.f.On("kubectl --context ois-comptest get namespace fake -o json", execx.Result{Stdout: []byte(`{"metadata": {"name": "fake"}}`)}, nil)
	code, _, errOut := c.run("pause", "fake")
	if code != ExitError || errOut != "error: pause fake: namespace \"fake\" exists but was not created by ois; refusing to scale it\n" {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	if len(c.scaleCalls()) != 0 {
		t.Fatalf("scaled %v", c.scaleCalls())
	}
}

func TestPauseUnknownAndNonMinikube(t *testing.T) {
	c := newCompTest(t)
	if _, _, errOut := c.run("pause", "unknown"); errOut != "error: unknown component \"unknown\" (enabled: fake, fake2)\n" {
		t.Fatalf("stderr %q", errOut)
	}
	code, _, errOut := c.runWith(&GlobalOptions{terminal: func(io.Reader) bool { return false }}, "resume", "--profile", "lake")
	if code != ExitError || errOut != "error: refusing to resume components on a non-minikube cluster without --yes when not interactive\n" {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	if calls := c.f.CommandLines(); len(calls) != 0 {
		t.Fatalf("calls %v", calls)
	}
	g := &GlobalOptions{terminal: func(io.Reader) bool { return true }, stdin: strings.NewReader("y\n")}
	code, out, errOut := c.runWith(g, "pause", "--profile", "lake")
	if code != ExitOK || !strings.HasPrefix(errOut, `Pause fake2, fake in context "lake-admin" (profile lake)? [y/N] `) {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	if out != "⏸ fake2 paused (0 workloads)\n⏸ fake paused (0 workloads)\n" {
		t.Fatalf("stdout %q", out)
	}
}

func TestStatusPaused(t *testing.T) {
	c := newCompTest(t)
	c.owned("ois-comptest", "fake2", pausedDeploy)
	code, out, errOut := c.run("status")
	if code != ExitOK {
		t.Fatalf("code %d stderr %q stdout\n%s", code, errOut, out)
	}
	want := "COMPONENT  NAMESPACE  READY   SUMMARY\n" +
		"fake       fake       yes     fake ok\n" +
		"fake2      fake2      paused  paused — run \"ois resume fake2\"\n"
	if out != want {
		t.Fatalf("stdout\n%s\nwant\n%s", out, want)
	}
}
