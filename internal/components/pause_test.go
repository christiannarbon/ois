package components

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/christiannarbon/ois/internal/cluster"
	"github.com/christiannarbon/ois/internal/execx"
	"github.com/christiannarbon/ois/internal/spec"
)

const (
	nsGet       = "kubectl --context ois-demo get namespace test-store -o json"
	workloadGet = "kubectl --context ois-demo -n test-store get deployment,statefulset -o json"
	ownedNS     = `{"metadata": {"name": "test-store", "labels": {"app.kubernetes.io/managed-by": "ois", "app.kubernetes.io/part-of": "demo"}}}`
	running     = `{"items": [
	  {"kind": "StatefulSet", "metadata": {"name": "db"}, "spec": {"replicas": 1}},
	  {"kind": "Deployment", "metadata": {"name": "api"}, "spec": {"replicas": 2}}]}`
	paused = `{"items": [
	  {"kind": "StatefulSet", "metadata": {"name": "db", "annotations": {"ois/paused-replicas": "1"}}, "spec": {"replicas": 0}},
	  {"kind": "Deployment", "metadata": {"name": "api", "annotations": {"ois/paused-replicas": "2"}}, "spec": {"replicas": 0}}]}`
)

func pauseDeployer(t *testing.T, f *execx.Fake, c Component) Deployer {
	t.Helper()
	target := cluster.Target{Project: "demo", Profile: "dev", Kind: spec.TargetMinikube, Context: "ois-demo"}
	return NewDeployer(f, target, testRenderContext(t, tierSpec, spec.TierDev, nil), c, nil, t.TempDir(), &strings.Builder{})
}

func out(s string) execx.Result { return execx.Result{Stdout: []byte(s)} }

func scaleCalls(f *execx.Fake) []string {
	var got []string
	for _, l := range f.CommandLines() {
		if strings.Contains(l, " scale ") || strings.Contains(l, " annotate ") {
			got = append(got, strings.TrimPrefix(l, "kubectl --context ois-demo -n test-store "))
		}
	}
	return got
}

func TestPauseResumeRoundTrip(t *testing.T) {
	c := &fake{name: "test-store"}
	f := (&execx.Fake{}).On(nsGet, out(ownedNS), nil).On(workloadGet, out(running), nil)
	d := pauseDeployer(t, f, c)
	ctx := context.Background()

	if p, err := IsPaused(ctx, c, d); err != nil || p {
		t.Fatalf("running: paused %v, %v", p, err)
	}
	n, err := Pause(ctx, c, d)
	if err != nil || n != 2 {
		t.Fatalf("pause: %d, %v", n, err)
	}
	want := []string{
		"annotate deployment/api ois/paused-replicas=2 --overwrite",
		"scale deployment/api --replicas=0",
		"annotate statefulset/db ois/paused-replicas=1 --overwrite",
		"scale statefulset/db --replicas=0",
	}
	if got := scaleCalls(f); !slices.Equal(got, want) {
		t.Fatalf("pause calls\n%s", strings.Join(got, "\n"))
	}

	f = (&execx.Fake{}).On(nsGet, out(ownedNS), nil).On(workloadGet, out(paused), nil)
	d = pauseDeployer(t, f, c)
	if p, err := IsPaused(ctx, c, d); err != nil || !p {
		t.Fatalf("paused: %v, %v", p, err)
	}
	if n, err := Pause(ctx, c, d); err != nil || n != 0 || len(scaleCalls(f)) != 0 {
		t.Fatalf("second pause: %d, %v, %v", n, err, scaleCalls(f))
	}
	n, err = Resume(ctx, c, d)
	if err != nil || n != 2 {
		t.Fatalf("resume: %d, %v", n, err)
	}
	want = []string{
		"scale deployment/api --replicas=2",
		"annotate deployment/api ois/paused-replicas-",
		"scale statefulset/db --replicas=1",
		"annotate statefulset/db ois/paused-replicas-",
	}
	if got := scaleCalls(f); !slices.Equal(got, want) {
		t.Fatalf("resume calls\n%s", strings.Join(got, "\n"))
	}

	f = (&execx.Fake{}).On(nsGet, out(ownedNS), nil).On(workloadGet, out(running), nil)
	if n, err := Resume(ctx, c, pauseDeployer(t, f, c)); err != nil || n != 0 || len(scaleCalls(f)) != 0 {
		t.Fatalf("resume when running: %d, %v, %v", n, err, scaleCalls(f))
	}
}

func TestPauseDefaultReplicas(t *testing.T) {
	c := &fake{name: "test-store"}
	f := (&execx.Fake{}).On(nsGet, out(ownedNS), nil).
		On(workloadGet, out(`{"items": [{"kind": "Deployment", "metadata": {"name": "web"}, "spec": {}}]}`), nil)
	if _, err := Pause(context.Background(), c, pauseDeployer(t, f, c)); err != nil {
		t.Fatal(err)
	}
	if got := scaleCalls(f); got[0] != "annotate deployment/web ois/paused-replicas=1 --overwrite" {
		t.Fatalf("calls %v", got)
	}
}

func TestPauseRefusesForeignNamespace(t *testing.T) {
	c := &fake{name: "test-store"}
	for labels, want := range map[string]string{
		`{}`: `namespace "test-store" exists but was not created by ois; refusing to scale it`,
		`{"app.kubernetes.io/managed-by": "ois", "app.kubernetes.io/part-of": "other"}`: `namespace "test-store" belongs to ois project "other", not "demo"; refusing to scale it`,
	} {
		f := (&execx.Fake{}).On(nsGet, out(`{"metadata": {"labels": `+labels+`}}`), nil).On(workloadGet, out(running), nil)
		d := pauseDeployer(t, f, c)
		if _, err := Pause(context.Background(), c, d); err == nil || err.Error() != want {
			t.Fatalf("pause err %v, want %q", err, want)
		}
		if _, err := Resume(context.Background(), c, d); err == nil || err.Error() != want {
			t.Fatalf("resume err %v, want %q", err, want)
		}
		if len(scaleCalls(f)) != 0 || slices.Contains(f.CommandLines(), workloadGet) {
			t.Fatalf("touched workloads: %v", f.CommandLines())
		}
	}
}

func TestPauseMissingNamespace(t *testing.T) {
	c := &fake{name: "test-store"}
	f := &execx.Fake{}
	if n, err := Pause(context.Background(), c, pauseDeployer(t, f, c)); err != nil || n != 0 {
		t.Fatalf("%d, %v", n, err)
	}
	if got := f.CommandLines(); !slices.Equal(got, []string{nsGet}) {
		t.Fatalf("calls %v", got)
	}
}

func TestResumeBadAnnotation(t *testing.T) {
	c := &fake{name: "test-store"}
	f := (&execx.Fake{}).On(nsGet, out(ownedNS), nil).
		On(workloadGet, out(`{"items": [{"kind": "Deployment", "metadata": {"name": "web", "annotations": {"ois/paused-replicas": "two"}}}]}`), nil)
	if _, err := Resume(context.Background(), c, pauseDeployer(t, f, c)); err == nil ||
		!strings.Contains(err.Error(), `bad ois/paused-replicas annotation "two"`) {
		t.Fatalf("err %v", err)
	}
}

func TestIsPausedPartlyOrEmpty(t *testing.T) {
	c := &fake{name: "test-store"}
	for body, want := range map[string]bool{
		`{"items": []}`: false,
		`{"items": [{"kind": "Deployment", "metadata": {"name": "a", "annotations": {"ois/paused-replicas": "1"}}},
		            {"kind": "Deployment", "metadata": {"name": "b"}}]}`: false,
	} {
		f := (&execx.Fake{}).On(workloadGet, out(body), nil)
		if p, err := IsPaused(context.Background(), c, pauseDeployer(t, f, c)); err != nil || p != want {
			t.Fatalf("%s: %v, %v", body, p, err)
		}
	}
}

// operated stands in for a component whose operator would undo plain scaling.
type operated struct {
	fake
	calls []string
	err   error
}

func (o *operated) Pause(context.Context, Deployer) error {
	o.calls = append(o.calls, "pause")
	return o.err
}
func (o *operated) Resume(context.Context, Deployer) error {
	o.calls = append(o.calls, "resume")
	return o.err
}
func (o *operated) Paused(context.Context, Deployer) (bool, error) {
	o.calls = append(o.calls, "paused")
	return true, o.err
}

func TestPauseUsesPauser(t *testing.T) {
	c := &operated{fake: fake{name: "test-store"}}
	f := (&execx.Fake{}).On(nsGet, out(ownedNS), nil).On(workloadGet, out(running), nil)
	d := pauseDeployer(t, f, c)
	ctx := context.Background()
	if _, err := Pause(ctx, c, d); err != nil {
		t.Fatal(err)
	}
	if p, err := IsPaused(ctx, c, d); err != nil || !p {
		t.Fatalf("paused %v, %v", p, err)
	}
	if _, err := Resume(ctx, c, d); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.calls, []string{"pause", "paused", "resume"}) {
		t.Fatalf("calls %v", c.calls)
	}
	if got := f.CommandLines(); len(got) != 0 {
		t.Fatalf("generic commands recorded: %v", got)
	}
	c.err = errors.New("operator says no")
	if _, err := Pause(ctx, c, d); err == nil || err.Error() != "operator says no" {
		t.Fatalf("err %v", err)
	}
}

// An annotated workload that runs again (a pause cut short, or a deploy that restored the
// chart's replicas) is not paused: pause records its current count and scales it down.
func TestPauseAnnotatedButRunning(t *testing.T) {
	c := &fake{name: "test-store"}
	half := `{"items": [
	  {"kind": "StatefulSet", "metadata": {"name": "db", "annotations": {"ois/paused-replicas": "1"}}, "spec": {"replicas": 0}},
	  {"kind": "Deployment", "metadata": {"name": "api", "annotations": {"ois/paused-replicas": "2"}}, "spec": {"replicas": 3}}]}`
	f := (&execx.Fake{}).On(nsGet, out(ownedNS), nil).On(workloadGet, out(half), nil)
	d := pauseDeployer(t, f, c)
	ctx := context.Background()
	if p, err := IsPaused(ctx, c, d); err != nil || p {
		t.Fatalf("half paused reported as paused: %v, %v", p, err)
	}
	n, err := Pause(ctx, c, d)
	if err != nil || n != 1 {
		t.Fatalf("pause: %d, %v", n, err)
	}
	want := []string{
		"annotate deployment/api ois/paused-replicas=3 --overwrite",
		"scale deployment/api --replicas=0",
	}
	if got := scaleCalls(f); !slices.Equal(got, want) {
		t.Fatalf("calls\n%s", strings.Join(got, "\n"))
	}
}
