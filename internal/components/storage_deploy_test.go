package components

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/christiannarbon/ois/internal/cluster"
	"github.com/christiannarbon/ois/internal/creds"
	"github.com/christiannarbon/ois/internal/execx"
	"github.com/christiannarbon/ois/internal/kube"
	"github.com/christiannarbon/ois/internal/spec"
)

const (
	testAccess = "AKIATESTACCESSKEY001"
	testSecret = "testsecretkeytestsecretkeytestsecretkey0"
)

var storageTarget = cluster.Target{Project: "demo", Profile: "dev", Kind: spec.TargetMinikube, Context: "ois-demo"}

// storageDeployer renders storage into a temp dir and returns a real Deployer on f.
func storageDeployer(t *testing.T, f execx.Runner, prefix string) (Deployer, string) {
	t.Helper()
	v := maps.Clone(storageVersions)
	v["RUSTFS_CHART_REPO"], v["RUSTFS_CHART_VERSION"] = "https://charts.example.org", "9.9.9"
	rc := testRenderContext(t, storageSpec, spec.TierDev, v)
	rc.Profile.NamespacePrefix = prefix
	files, err := (&Storage{}).Render(rc)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, file := range files {
		p := filepath.Join(dir, filepath.FromSlash(file.Path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, file.Content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return NewDeployer(f, storageTarget, rc, &Storage{}, files, dir, io.Discard), dir
}

func storageSecretJSON(access, secret string) execx.Result {
	b, _ := json.Marshal(map[string]any{"data": map[string]string{
		"access-key": base64.StdEncoding.EncodeToString([]byte(access)),
		"secret-key": base64.StdEncoding.EncodeToString([]byte(secret)),
	}})
	return execx.Result{Stdout: b}
}

var completeJob = execx.Result{Stdout: []byte(`{"status": {"succeeded": 1, "conditions": [{"type": "Complete", "status": "True"}]}}`)}

// storageFake answers the credentials read and the buckets Job wait in namespace ns.
func storageFake(ns string) *execx.Fake {
	k := "kubectl --context ois-demo -n " + ns + " "
	return (&execx.Fake{}).
		On(k+"get secret ois-storage-credentials", storageSecretJSON(testAccess, testSecret), nil).
		On(k+"get job ois-storage-buckets", completeJob, nil)
}

func stdin(t *testing.T, c execx.Cmd) string {
	t.Helper()
	if c.Stdin == nil {
		return ""
	}
	b, err := io.ReadAll(c.Stdin)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestStorageDeploy(t *testing.T) {
	f := storageFake("storage")
	d, dir := storageDeployer(t, f, "")
	if err := (&Storage{}).Deploy(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	const k = "kubectl --context ois-demo "
	apply := k + "apply --server-side --field-manager=ois --force-conflicts -f -"
	values := func(name string) string { return " -f " + filepath.Join(dir, "storage", name) }
	want := []string{
		k + "-n storage get secret ois-storage-credentials -o json",
		"helm upgrade --install rustfs rustfs --repo https://charts.example.org --version 9.9.9" +
			" --namespace storage --create-namespace --kube-context ois-demo --history-max 5" +
			values("values.yaml") + values("values-dev.yaml") + values("values-images.yaml") +
			values("values-credentials.yaml") + " --wait --timeout 5m0s",
		k + "-n storage rollout status deployment/rustfs --timeout=180s",
		apply,
		k + "-n storage get configmap ois-jobs -o json",
		k + "-n storage delete job/ois-storage-buckets --ignore-not-found --wait=true",
		apply,
		k + "-n storage get job ois-storage-buckets -o json",
		k + "-n storage patch configmap ois-jobs",
	}
	got := f.CommandLines()
	if len(got) < len(want) {
		t.Fatalf("calls\n%s", strings.Join(got, "\n"))
	}
	for i, w := range want {
		if !strings.HasPrefix(got[i], w) {
			t.Fatalf("call %d\ngot  %s\nwant %s\nall:\n%s", i, got[i], w, strings.Join(got, "\n"))
		}
	}
	if s := stdin(t, f.Calls[3]); !strings.Contains(s, "kind: Service") {
		t.Errorf("first apply is not the Service:\n%s", s)
	}
	if s := stdin(t, f.Calls[6]); !strings.Contains(s, "kind: Job") || !strings.Contains(s, "ois/job-kind: setup") {
		t.Errorf("second apply is not the setup Job:\n%s", s)
	}

	b, err := os.ReadFile(filepath.Join(dir, "storage", "values-credentials.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	wantValues := "podAnnotations:\n  ois/credentials-hash: \"" + credentialsHash([]byte(testAccess), []byte(testSecret)) + "\"\n"
	if string(b) != wantValues {
		t.Errorf("values-credentials.yaml\n%s\nwant\n%s", b, wantValues)
	}
	for _, line := range append(got, string(b)) {
		if strings.Contains(line, testAccess) || strings.Contains(line, testSecret) {
			t.Errorf("credential value leaked: %s", line)
		}
	}
}

func TestStorageDeployNamespacePrefix(t *testing.T) {
	f := storageFake("lake-storage")
	d, _ := storageDeployer(t, f, "lake-")
	if err := (&Storage{}).Deploy(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	for i, line := range f.CommandLines() {
		switch {
		case strings.HasPrefix(line, "helm "):
			if !strings.Contains(line, " --namespace lake-storage ") {
				t.Errorf("helm without lake-storage: %s", line)
			}
		case strings.Contains(line, " apply "):
			if s := stdin(t, f.Calls[i]); !strings.Contains(s, "\n  namespace: lake-storage\n") {
				t.Errorf("applied manifest not in lake-storage:\n%s", s)
			}
		case !strings.Contains(line, " -n lake-storage "):
			t.Errorf("kubectl without lake-storage: %s", line)
		}
	}
}

// New credentials change the pod annotation, so helm rolls RustFS like the script's restart.
func TestStorageDeployCredentialsRollPod(t *testing.T) {
	hashFor := func(access, secret string) string {
		f := storageFake("storage").On("kubectl --context ois-demo -n storage get secret ois-storage-credentials",
			storageSecretJSON(access, secret), nil)
		d, dir := storageDeployer(t, f, "")
		if err := (&Storage{}).Deploy(context.Background(), d); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dir, "storage", "values-credentials.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	a := hashFor(testAccess, testSecret)
	if a != hashFor(testAccess, testSecret) {
		t.Error("same credentials gave a different annotation")
	}
	if a == hashFor(testAccess, testSecret+"x") {
		t.Error("new credentials kept the annotation")
	}
}

// A dry run reads no Secret and still prints every command.
func TestStorageDeployDryRun(t *testing.T) {
	var out bytes.Buffer
	d, _ := storageDeployer(t, execx.NewDryRun(&out), "")
	if err := (&Storage{}).Deploy(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"helm upgrade --install rustfs", "rollout status deployment/rustfs", "delete job/ois-storage-buckets"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("dry run output has no %q:\n%s", want, out.String())
		}
	}
}

func TestStorageDeployErrors(t *testing.T) {
	boom := errors.New("boom")
	const k = "kubectl --context ois-demo -n storage "
	cases := []struct {
		name, prefix, want string
		calls              int
	}{
		{"secret", k + "get secret", "read storage credentials: boom", 1},
		{"helm", "helm upgrade", "install rustfs chart: boom", 2},
		{"rollout", k + "rollout status", "wait for rustfs: boom", 3},
		{"service", "kubectl --context ois-demo apply", "apply rustfs service: boom", 4},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := storageFake("storage").On(c.prefix, execx.Result{}, boom)
			d, _ := storageDeployer(t, f, "")
			err := (&Storage{}).Deploy(context.Background(), d)
			if err == nil || err.Error() != c.want {
				t.Fatalf("got %v, want %q", err, c.want)
			}
			if n := len(f.Calls); n != c.calls {
				t.Fatalf("ran %d calls after the failure:\n%s", n, strings.Join(f.CommandLines(), "\n"))
			}
		})
	}

	t.Run("job failed", func(t *testing.T) {
		f := storageFake("storage").
			On(k+"get job ois-storage-buckets", execx.Result{Stdout: []byte(`{"status": {"conditions": [{"type": "Failed", "status": "True", "reason": "BackoffLimitExceeded"}]}}`)}, nil).
			On(k+"logs job/ois-storage-buckets", execx.Result{Stdout: []byte("An error occurred (AccessDenied)\n")}, nil)
		d, _ := storageDeployer(t, f, "")
		err := (&Storage{}).Deploy(context.Background(), d)
		if err == nil || !strings.HasPrefix(err.Error(), "create buckets: job storage/ois-storage-buckets failed") ||
			!strings.Contains(err.Error(), "An error occurred (AccessDenied)") {
			t.Fatalf("got %v", err)
		}
	})
}

func TestStorageRequiredSecrets(t *testing.T) {
	got := (&Storage{}).RequiredSecrets(RenderContext{})
	if len(got) != 2 {
		t.Fatalf("got %d specs", len(got))
	}
	s3, root := got[0], got[1]
	if s3.Namespace != "storage" || s3.Name != "ois-storage-credentials" || !s3.Show ||
		!slices.Equal(s3.Keys, []string{"access-key", "secret-key"}) ||
		!maps.Equal(s3.Generate, map[string]int{"access-key": 20, "secret-key": 40}) || s3.CopyFrom != nil {
		t.Errorf("S3 spec %+v", s3)
	}
	if root.Namespace != "storage" || root.Name != "rustfs-root" || len(root.Generate) != 0 || root.CopyFrom == nil ||
		root.CopyFrom.Namespace != "storage" || root.CopyFrom.Name != "ois-storage-credentials" ||
		!maps.Equal(root.CopyFrom.KeyMap, map[string]string{"RUSTFS_ACCESS_KEY": "access-key", "RUSTFS_SECRET_KEY": "secret-key"}) {
		t.Errorf("root spec %+v (copy %+v)", root, root.CopyFrom)
	}
}

// secretRunner keeps applied Secrets so a later `get secret` returns them, like a cluster.
type secretRunner struct {
	*execx.Fake
	secrets map[string]map[string]string // name -> base64 data
	order   []string
}

func (s *secretRunner) Run(ctx context.Context, c execx.Cmd) (execx.Result, error) {
	line := strings.Join(append([]string{c.Name}, c.Args...), " ")
	if c.Stdin != nil && strings.Contains(line, " apply ") {
		b, _ := io.ReadAll(c.Stdin)
		var obj struct {
			Kind       string
			Metadata   struct{ Name string }
			StringData map[string]string
		}
		if err := json.Unmarshal(b, &obj); err == nil && obj.Kind == "Secret" {
			data := map[string]string{}
			for key, v := range obj.StringData {
				data[key] = base64.StdEncoding.EncodeToString([]byte(v))
			}
			s.secrets[obj.Metadata.Name] = data
			s.order = append(s.order, obj.Metadata.Name)
		}
		c.Stdin = bytes.NewReader(b)
	}
	for name, data := range s.secrets {
		if strings.HasSuffix(line, " get secret "+name+" -o json") {
			b, _ := json.Marshal(map[string]any{"data": data})
			return execx.Result{Stdout: b}, nil
		}
	}
	return s.Fake.Run(ctx, c)
}

// ois deploy ensures the specs in order: the credentials are generated, then rustfs-root
// copies the same values under the chart's key names.
func TestStorageSecretsEnsureInOrder(t *testing.T) {
	r := &secretRunner{Fake: &execx.Fake{}, secrets: map[string]map[string]string{}}
	store := &creds.Store{Kube: kube.New(r, storageTarget)}
	prefix := func(base string) string { return base }
	for _, sp := range (&Storage{}).RequiredSecrets(RenderContext{}) {
		if _, err := store.Ensure(context.Background(), sp.Namespace, sp, prefix); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(r.order, []string{"ois-storage-credentials", "rustfs-root"}) {
		t.Fatalf("applied %q", r.order)
	}
	src, root := r.secrets["ois-storage-credentials"], r.secrets["rustfs-root"]
	decode := func(v string) string { b, _ := base64.StdEncoding.DecodeString(v); return string(b) }
	if len(decode(src["access-key"])) != 20 || len(decode(src["secret-key"])) != 40 {
		t.Fatalf("generated lengths %d/%d", len(decode(src["access-key"])), len(decode(src["secret-key"])))
	}
	if root["RUSTFS_ACCESS_KEY"] != src["access-key"] || root["RUSTFS_SECRET_KEY"] != src["secret-key"] || len(root) != 2 {
		t.Fatalf("rustfs-root does not mirror the credentials: %v", slices.Sorted(maps.Keys(root)))
	}
}

func TestStorageOpenTargets(t *testing.T) {
	got := (&Storage{}).OpenTargets()
	want := []UIEndpoint{
		{Name: "console", Namespace: "storage", Service: "rustfs", Port: 9001, LocalPort: 9001, Scheme: "http", Path: "/"},
		{Name: "s3", Namespace: "storage", Service: "rustfs", Port: 9000, LocalPort: 9000, Scheme: "http", Path: "/"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v", got)
	}
	var _ Opener = &Storage{}
}

func podsJSON(ready ...bool) execx.Result {
	items := []any{}
	for _, r := range ready {
		status := "False"
		if r {
			status = "True"
		}
		items = append(items, map[string]any{"status": map[string]any{"conditions": []any{
			map[string]string{"type": "PodScheduled", "status": "True"},
			map[string]string{"type": "Ready", "status": status},
		}}})
	}
	b, _ := json.Marshal(map[string]any{"items": items})
	return execx.Result{Stdout: b}
}

func TestStorageStatus(t *testing.T) {
	const (
		helmStatus = "helm status rustfs -n storage --kube-context ois-demo -o json"
		getPods    = "kubectl --context ois-demo -n storage get pods -l app.kubernetes.io/name=rustfs,app.kubernetes.io/instance=rustfs -o json"
		getJob     = "kubectl --context ois-demo -n storage get job ois-storage-buckets -o json"
	)
	deployed := execx.Result{Stdout: []byte(`{"info": {"status": "deployed"}}`)}
	runningJob := execx.Result{Stdout: []byte(`{"status": {"active": 1}}`)}
	cases := []struct {
		name              string
		helm, pods, job   execx.Result
		ready             bool
		summary, details0 string
	}{
		{"healthy", deployed, podsJSON(true), completeJob, true, "rustfs 1/1 ready, buckets ok", "helm release rustfs: deployed"},
		{"pod not ready", deployed, podsJSON(false), completeJob, false, "rustfs 0/1 ready, buckets ok", "helm release rustfs: deployed"},
		{"job running", deployed, podsJSON(true), runningJob, false, "rustfs 1/1 ready, buckets job not complete", "helm release rustfs: deployed"},
		{"failed release", execx.Result{Stdout: []byte(`{"info": {"status": "failed"}}`)}, podsJSON(true), completeJob, false,
			"release failed, rustfs 1/1 ready, buckets ok", "helm release rustfs: failed"},
		{"nothing installed", execx.Result{}, execx.Result{Stdout: []byte(`{"items": []}`)}, execx.Result{}, false,
			"release not installed, rustfs 0/0 ready, buckets not created", "helm release rustfs: not installed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := (&execx.Fake{}).On(helmStatus, c.helm, nil).On(getPods, c.pods, nil).On(getJob, c.job, nil)
			d, _ := storageDeployer(t, f, "")
			h, err := (&Storage{}).Status(context.Background(), d)
			if err != nil {
				t.Fatal(err)
			}
			if h.Ready != c.ready || h.Summary != c.summary || len(h.Details) != 3 || h.Details[0] != c.details0 {
				t.Fatalf("got %+v", h)
			}
			if !slices.Equal(f.CommandLines(), []string{helmStatus, getPods, getJob}) {
				t.Fatalf("calls %q", f.CommandLines())
			}
		})
	}

	t.Run("bad pod json", func(t *testing.T) {
		f := (&execx.Fake{}).On(helmStatus, deployed, nil).On(getPods, execx.Result{Stdout: []byte("{")}, nil)
		d, _ := storageDeployer(t, f, "")
		if _, err := (&Storage{}).Status(context.Background(), d); err == nil || !strings.Contains(err.Error(), "reading rustfs pods") {
			t.Fatalf("got %v", err)
		}
	})
}
