package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/christiannarbon/ois/internal/cluster"
	"github.com/christiannarbon/ois/internal/components"
	"github.com/christiannarbon/ois/internal/creds"
	"github.com/christiannarbon/ois/internal/execx"
	"github.com/christiannarbon/ois/internal/kube"
	"github.com/christiannarbon/ois/internal/spec"
)

// newCompTest registers only the fake components, so the real ones (storage) never run
// here even though every valid spec enables storage.
const compSpec = `apiVersion: ois/v1alpha1
project: comptest
components: {storage: {}}
profiles:
  lake: {target: kubernetes, context: lake-admin, namespace_prefix: lake-, secrets: generate}
  prod: {target: kubernetes, context: prod-admin}
`

const compContexts = "kubectl config get-contexts -o name"

// fakeState drives the fake components; reset by newCompTest.
var fakeState struct {
	disabled  map[string]bool
	deployed  []string
	deployErr map[string]error
	health    map[string]components.Health
	onDeploy  func(name string)
}

type fakeComp struct {
	name, file string
	deps       []string
	secrets    func(rc components.RenderContext) []components.SecretSpec
}

func (f *fakeComp) Name() string                { return f.name }
func (f *fakeComp) BaseNamespace() string       { return f.name }
func (f *fakeComp) DependsOn() []string         { return f.deps }
func (f *fakeComp) Enabled(*spec.Resolved) bool { return !fakeState.disabled[f.name] }
func (f *fakeComp) RequiredSecrets(rc components.RenderContext) []components.SecretSpec {
	return f.secrets(rc)
}
func (f *fakeComp) Render(rc components.RenderContext) ([]components.File, error) {
	return []components.File{{
		Path:    f.name + "/" + f.file,
		Kind:    components.KindHelmValues,
		Content: []byte("namespace: " + rc.Namespace(f.name) + "\n"),
	}}, nil
}
func (f *fakeComp) Deploy(ctx context.Context, d components.Deployer) error {
	fakeState.deployed = append(fakeState.deployed, f.name)
	if fakeState.onDeploy != nil {
		fakeState.onDeploy(f.name)
	}
	if err := fakeState.deployErr[f.name]; err != nil {
		return err
	}
	if _, err := os.Stat(d.FilePath(d.Files()[0])); err != nil {
		return err
	}
	return d.Kube().Apply(ctx, d.Files()[0].Content)
}
func (f *fakeComp) Status(context.Context, components.Deployer) (components.Health, error) {
	h, ok := fakeState.health[f.name]
	if !ok {
		return components.Health{Ready: true, Summary: f.name + " ok"}, nil
	}
	if h.Summary == "err" {
		return components.Health{}, errors.New("cannot reach " + f.name)
	}
	return h, nil
}

var fakeComps = []components.Component{
	&fakeComp{name: "fake", file: "values.yaml",
		secrets: func(components.RenderContext) []components.SecretSpec {
			return []components.SecretSpec{{
				Label: "Fake (root)", Namespace: "fake", Name: "ois-fake-credentials",
				Keys: []string{"user", "password"}, Fixed: map[string]string{"user": "admin"},
				Generate: map[string]int{"password": 16}, Show: true,
			}}
		}},
	&fakeComp{name: "fake2", file: "config.yaml", deps: []string{"fake"},
		secrets: func(components.RenderContext) []components.SecretSpec {
			return []components.SecretSpec{{
				Label: "Fake (fake2)", Namespace: "fake2", Name: "ois-fake2-fake",
				Keys:     []string{"user", "password"},
				CopyFrom: &components.SecretRef{Namespace: "fake", Name: "ois-fake-credentials"},
			}}
		}},
}

type compTest struct {
	t   *testing.T
	dir string
	f   *execx.Fake
}

func newCompTest(t *testing.T) *compTest {
	t.Helper()
	fakeState.disabled, fakeState.deployed = map[string]bool{}, nil
	fakeState.deployErr, fakeState.health = map[string]error{}, map[string]components.Health{}
	fakeState.onDeploy = nil
	t.Cleanup(components.ReplaceAll(fakeComps...))
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ois.yaml"), []byte(compSpec), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	f := (&execx.Fake{}).On(compContexts, execx.Result{Stdout: []byte("ois-comptest\nlake-admin\nprod-admin\n")}, nil)
	return &compTest{t: t, dir: dir, f: f}
}

func (c *compTest) run(args ...string) (code int, stdout, stderr string) {
	return c.runWith(&GlobalOptions{}, args...)
}

// runWith is run with test-only GlobalOptions fields (stdin, terminal) preset.
func (c *compTest) runWith(g *GlobalOptions, args ...string) (code int, stdout, stderr string) {
	var out, errBuf bytes.Buffer
	g.Stdout, g.Stderr, g.runnerOverride = &out, &errBuf, c.f
	root := newRootCommand(g)
	root.SetArgs(args)
	code = run(root, &errBuf)
	return code, out.String(), errBuf.String()
}

func secretJSON(data map[string]string) execx.Result {
	enc := map[string]string{}
	for k, v := range data {
		enc[k] = base64.StdEncoding.EncodeToString([]byte(v))
	}
	b, _ := json.Marshal(map[string]any{"data": enc})
	return execx.Result{Stdout: b}
}

func (c *compTest) secret(ctx, ns, name string, data map[string]string) {
	c.f.On("kubectl --context "+ctx+" -n "+ns+" get secret "+name, secretJSON(data), nil)
}

// kubectlCalls returns the recorded kubectl calls without the context lookup, with the
// object kind and name of each apply read from its stdin.
func (c *compTest) kubectlCalls() []string {
	var out []string
	for _, cmd := range c.f.Calls {
		line := strings.Join(append([]string{cmd.Name}, cmd.Args...), " ")
		if line == compContexts {
			continue
		}
		if slices.Contains(cmd.Args, "apply") && cmd.Stdin != nil {
			b, _ := readAll(cmd)
			var obj struct {
				Kind     string
				Metadata struct{ Name, Namespace string }
			}
			if json.Unmarshal(b, &obj) == nil && obj.Kind != "" {
				line = "apply " + obj.Kind + " " + strings.TrimPrefix(obj.Metadata.Namespace+"/", "/") + obj.Metadata.Name
			} else {
				line = "apply " + strings.TrimSpace(string(b))
			}
		}
		out = append(out, line)
	}
	return out
}

func readAll(cmd execx.Cmd) ([]byte, error) {
	var b bytes.Buffer
	_, err := b.ReadFrom(cmd.Stdin)
	cmd.Stdin = bytes.NewReader(b.Bytes())
	return b.Bytes(), err
}

func TestRenderNoCluster(t *testing.T) {
	c := newCompTest(t)
	t.Setenv("PATH", "")
	code, out, errOut := c.run("render", "-o", "out")
	if code != ExitOK {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	if want := "out/fake/values.yaml\nout/fake2/config.yaml\n"; out != want {
		t.Fatalf("stdout %q want %q", out, want)
	}
	if calls := c.f.CommandLines(); len(calls) != 0 {
		t.Fatalf("render ran %v", calls)
	}
	b, err := os.ReadFile(filepath.Join(c.dir, "out", "fake", "values.yaml"))
	if err != nil || string(b) != "namespace: fake\n" {
		t.Fatalf("values.yaml %q, %v", b, err)
	}
}

func TestRenderDefaultDirProfileAndStaleFiles(t *testing.T) {
	c := newCompTest(t)
	stale := filepath.Join(c.dir, ".ois", "render", "lake", "fake", "old.yaml")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{stale, filepath.Join(filepath.Dir(stale), components.RenderMarker)} {
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	code, out, errOut := c.run("render", "fake", "--profile", "lake")
	if code != ExitOK {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	if want := ".ois/render/lake/fake/values.yaml\n"; out != want {
		t.Fatalf("stdout %q want %q", out, want)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale file kept: %v", err)
	}
	b, _ := os.ReadFile(filepath.Join(c.dir, ".ois", "render", "lake", "fake", "values.yaml"))
	if string(b) != "namespace: lake-fake\n" {
		t.Fatalf("values.yaml %q", b)
	}
}

func TestDeployOrderSecretsAndOutput(t *testing.T) {
	c := newCompTest(t)
	c.secret("ois-comptest", "fake", "ois-fake-credentials", map[string]string{"user": "admin", "password": "s3cr3t-value"})
	code, out, errOut := c.run("deploy")
	if code != ExitOK {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	if !slices.Equal(fakeState.deployed, []string{"fake", "fake2"}) {
		t.Fatalf("deployed %v", fakeState.deployed)
	}
	want := []string{
		"kubectl --context ois-comptest get namespace fake -o json",
		"apply Namespace fake",
		"kubectl --context ois-comptest -n fake get secret ois-fake-credentials -o json",
		"kubectl --context ois-comptest -n fake get deployment,statefulset -o json",
		"apply namespace: fake",
		"kubectl --context ois-comptest get namespace fake2 -o json",
		"apply Namespace fake2",
		"kubectl --context ois-comptest -n fake2 get secret ois-fake2-fake -o json",
		"kubectl --context ois-comptest -n fake get secret ois-fake-credentials -o json",
		"apply Secret fake2/ois-fake2-fake",
		"kubectl --context ois-comptest -n fake2 get deployment,statefulset -o json",
		"apply namespace: fake2",
	}
	if got := c.kubectlCalls(); !slices.Equal(got, want) {
		t.Fatalf("calls\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if c.f.CommandLines()[0] != compContexts {
		t.Fatalf("context guard not first: %v", c.f.CommandLines())
	}
	re := regexp.MustCompile(`^▶ profile dev → context ois-comptest \(target minikube, tier dev\)
▶ deploying fake \(namespace fake\)
✓ fake deployed \(\d+s\)
▶ deploying fake2 \(namespace fake2\)
✓ fake2 deployed \(\d+s\)
run "ois status" to check health
$`)
	if !re.MatchString(out) {
		t.Fatalf("stdout\n%s", out)
	}
	if strings.Contains(out+errOut, "s3cr3t-value") {
		t.Fatal("deploy printed a secret value")
	}
	if _, err := os.Stat(filepath.Join(c.dir, ".ois", "deploy", "dev", "fake2", "config.yaml")); err != nil {
		t.Fatal(err)
	}
}

func TestDeployGeneratesSecret(t *testing.T) {
	c := newCompTest(t)
	fakeState.disabled["fake2"] = true
	code, _, errOut := c.run("deploy")
	if code != ExitOK {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	var applied map[string]any
	for _, cmd := range c.f.Calls {
		if slices.Contains(cmd.Args, "apply") && len(cmd.Secrets) > 0 {
			b, _ := readAll(cmd)
			_ = json.Unmarshal(b, &applied)
		}
	}
	data, _ := applied["stringData"].(map[string]any)
	if data["user"] != "admin" || len(data["password"].(string)) != 16 {
		t.Fatalf("generated secret %v", applied)
	}
}

func TestDeployNamespacePrefix(t *testing.T) {
	c := newCompTest(t)
	code, out, errOut := c.run("deploy", "fake", "--profile", "lake", "--yes")
	if code != ExitOK {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	calls := c.kubectlCalls()
	if calls[1] != "apply Namespace lake-fake" || !slices.Contains(calls, "apply Secret lake-fake/ois-fake-credentials") {
		t.Fatalf("calls %v", calls)
	}
	for _, line := range c.f.CommandLines()[1:] {
		if !strings.HasPrefix(line, "kubectl --context lake-admin ") {
			t.Fatalf("call outside the profile context: %q", line)
		}
	}
	if !strings.HasPrefix(out, "▶ profile lake → context lake-admin (target kubernetes, tier production)\n▶ deploying fake (namespace lake-fake)\n") {
		t.Fatalf("stdout %q", out)
	}
}

func TestDeployUnsupportedProfile(t *testing.T) {
	c := newCompTest(t)
	code, out, errOut := c.run("deploy", "--profile", "prod", "--yes")
	if code != ExitError {
		t.Fatalf("code %d", code)
	}
	want := "error: profile \"prod\" uses features this version of ois cannot deploy yet:\n" +
		"  - secrets: existing\n" +
		"run \"ois render --profile prod\" to inspect what would be applied\n"
	if errOut != want {
		t.Fatalf("stderr\n%s\nwant\n%s", errOut, want)
	}
	if out != "▶ profile prod → context prod-admin (target kubernetes, tier production)\n" {
		t.Fatalf("stdout %q", out)
	}
	if calls := c.f.CommandLines(); len(calls) != 0 || len(fakeState.deployed) != 0 {
		t.Fatalf("calls %v, deployed %v", calls, fakeState.deployed)
	}
	if code, _, _ := c.run("render", "--profile", "prod"); code != ExitOK {
		t.Fatalf("render of an unsupported profile: code %d", code)
	}
}

func TestDeployNonMinikubeNeedsYes(t *testing.T) {
	c := newCompTest(t)
	notTTY := func(io.Reader) bool { return false }
	code, _, errOut := c.runWith(&GlobalOptions{terminal: notTTY}, "deploy", "--profile", "lake")
	if code != ExitError || errOut != "error: refusing to deploy to a non-minikube cluster without --yes when not interactive\n" {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	if calls := c.f.CommandLines(); len(calls) != 0 || len(fakeState.deployed) != 0 {
		t.Fatalf("calls %v, deployed %v", calls, fakeState.deployed)
	}

	c.secret("lake-admin", "lake-fake", "ois-fake-credentials", map[string]string{"user": "admin", "password": "p"})
	code, _, errOut = c.runWith(&GlobalOptions{terminal: notTTY}, "deploy", "--profile", "lake", "--yes")
	if code != ExitOK || !slices.Equal(fakeState.deployed, []string{"fake", "fake2"}) {
		t.Fatalf("--yes: code %d stderr %q deployed %v", code, errOut, fakeState.deployed)
	}
}

func TestDeployNonMinikubePromptsOnTTY(t *testing.T) {
	tty := func(io.Reader) bool { return true }
	for _, tc := range []struct {
		answer string
		code   int
	}{{"y\n", ExitOK}, {"\n", ExitError}} {
		c := newCompTest(t)
		fakeState.disabled["fake2"] = true
		g := &GlobalOptions{terminal: tty, stdin: strings.NewReader(tc.answer)}
		code, _, errOut := c.runWith(g, "deploy", "--profile", "lake")
		if code != tc.code {
			t.Fatalf("answer %q: code %d stderr %q", tc.answer, code, errOut)
		}
		if !strings.HasPrefix(errOut, `Deploy fake to context "lake-admin" (profile lake)? [y/N] `) {
			t.Fatalf("answer %q: stderr %q", tc.answer, errOut)
		}
		if tc.code != ExitOK && len(c.f.Calls) != 0 {
			t.Fatalf("declined but ran %v", c.f.CommandLines())
		}
	}
}

func TestDeployMinikubeNeverPrompts(t *testing.T) {
	c := newCompTest(t)
	fakeState.disabled["fake2"] = true
	g := &GlobalOptions{terminal: func(io.Reader) bool { return true }, stdin: strings.NewReader("")}
	code, _, errOut := c.runWith(g, "deploy")
	if code != ExitOK || strings.Contains(errOut, "[y/N]") {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
}

// secrets: existing is refused by CheckSupported for now; the check itself stays ready.
func TestDeployExistingSecretsCheck(t *testing.T) {
	c := newCompTest(t)
	c.secret("prod-admin", "fake", "ois-fake-credentials", map[string]string{"user": "admin"})
	var out bytes.Buffer
	g := &GlobalOptions{Stdout: &out}
	rc := components.RenderContext{Profile: spec.ResolvedProfile{Secrets: spec.SecretsExisting}}
	k := kube.New(c.f, cluster.Target{Context: "prod-admin"})
	d := &deployRun{g: g, rc: rc, kube: k, store: &creds.Store{Kube: k}}
	specs := []components.SecretSpec{
		{Namespace: "fake", Name: "ois-fake-credentials", Keys: []string{"user", "password"}},
		{Namespace: "fake2", Name: "ois-fake2-fake", Keys: []string{"user"}},
	}
	err := d.ensureSecrets(context.Background(), "fake", specs)
	want := "secrets: existing — create these Secrets first:\n" +
		"  fake/ois-fake-credentials: password\n" +
		"  fake2/ois-fake2-fake: user"
	if err == nil || err.Error() != want {
		t.Fatalf("err %v\nwant\n%s", err, want)
	}
	for _, line := range c.f.CommandLines() {
		if strings.Contains(line, "apply") {
			t.Fatalf("existing mode wrote something: %q", line)
		}
	}
	g.DryRun = true
	if err := d.ensureSecrets(context.Background(), "fake", specs); err != nil || !strings.HasPrefix(out.String(), "note: dry run cannot read Secrets") {
		t.Fatalf("dry run: err %v stdout %q", err, out.String())
	}
}

func TestDeployStopsAtFirstFailure(t *testing.T) {
	c := newCompTest(t)
	fakeState.deployErr["fake"] = errors.New("helm upgrade failed")
	code, _, errOut := c.run("deploy")
	if code != ExitError {
		t.Fatalf("code %d", code)
	}
	if !slices.Equal(fakeState.deployed, []string{"fake"}) {
		t.Fatalf("deployed %v", fakeState.deployed)
	}
	want := "✗ fake failed: helm upgrade failed\ninspect rendered files in .ois/deploy/dev/fake/\n"
	if errOut != want {
		t.Fatalf("stderr %q want %q", errOut, want)
	}
}

func TestDeployNamedSkipsDependency(t *testing.T) {
	c := newCompTest(t)
	c.secret("ois-comptest", "fake", "ois-fake-credentials", map[string]string{"user": "admin", "password": "p"})
	code, out, errOut := c.run("deploy", "fake2")
	if code != ExitOK {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	if !slices.Equal(fakeState.deployed, []string{"fake2"}) {
		t.Fatalf("deployed %v", fakeState.deployed)
	}
	if !strings.HasPrefix(out, "▶ profile dev → context ois-comptest (target minikube, tier dev)\nnote: fake is a dependency of fake2 and was not redeployed\n▶ deploying fake2") {
		t.Fatalf("stdout %q", out)
	}
}

func TestDeployUnknown(t *testing.T) {
	c := newCompTest(t)
	code, _, errOut := c.run("deploy", "unknown")
	if code != ExitError || errOut != "error: unknown component \"unknown\" (enabled: fake, fake2)\n" {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	fakeState.disabled["fake2"] = true
	if _, _, errOut := c.run("deploy", "fake2"); errOut != "error: component \"fake2\" is not enabled in ois.yaml (enabled: fake)\n" {
		t.Fatalf("stderr %q", errOut)
	}
	if len(fakeState.deployed) != 0 {
		t.Fatalf("deployed %v", fakeState.deployed)
	}
}

func TestStatusUnhealthy(t *testing.T) {
	c := newCompTest(t)
	fakeState.health["fake2"] = components.Health{Summary: "0/1 pods ready", Details: []string{"pod fake2-0: CrashLoopBackOff"}}
	code, out, errOut := c.run("status", "--profile", "lake")
	if code != ExitError || errOut != "" {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	want := "COMPONENT  NAMESPACE   READY  SUMMARY\n" +
		"fake       lake-fake   yes    fake ok\n" +
		"fake2      lake-fake2  no     0/1 pods ready\n"
	if out != want {
		t.Fatalf("stdout\n%s\nwant\n%s", out, want)
	}
	_, out, _ = c.run("status", "--profile", "lake", "-v")
	if !strings.Contains(out, "fake2      lake-fake2  no     0/1 pods ready\n    pod fake2-0: CrashLoopBackOff\n") {
		t.Fatalf("verbose stdout\n%s", out)
	}
}

func TestStatusErrorIsNotReady(t *testing.T) {
	c := newCompTest(t)
	fakeState.health["fake"] = components.Health{Summary: "err"}
	code, out, _ := c.run("status")
	if code != ExitError || !strings.Contains(out, "fake       fake       no     cannot reach fake\n") {
		t.Fatalf("code %d stdout\n%s", code, out)
	}
	delete(fakeState.health, "fake")
	if code, _, _ := c.run("status"); code != ExitOK {
		t.Fatalf("healthy status code %d", code)
	}
}

func TestCreds(t *testing.T) {
	c := newCompTest(t)
	c.secret("ois-comptest", "fake", "ois-fake-credentials", map[string]string{"password": "s3cr3t", "user": "admin", "extra": "x"})
	code, out, errOut := c.run("creds", "fake")
	if code != ExitOK {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	want := "Fake (root)  [fake/ois-fake-credentials]\n" +
		"  user      admin\n" +
		"  password  s3cr3t\n"
	if out != want {
		t.Fatalf("stdout\n%s\nwant\n%s", out, want)
	}
	_, out, _ = c.run("creds", "fake", "--json")
	var got map[string]map[string]string
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	if len(got) != 1 || got["Fake (root)"]["password"] != "s3cr3t" || len(got["Fake (root)"]) != 2 {
		t.Fatalf("json %v", got)
	}
}

func TestCredsErrors(t *testing.T) {
	c := newCompTest(t)
	if _, _, errOut := c.run("creds", "fake2"); errOut != "error: component \"fake2\" has no credentials\n" {
		t.Fatalf("stderr %q", errOut)
	}
	if _, _, errOut := c.run("creds", "fake"); !strings.Contains(errOut, "Secret fake/ois-fake-credentials not found") {
		t.Fatalf("stderr %q", errOut)
	}
	if code, _, _ := c.run("creds"); code != ExitError {
		t.Fatalf("creds with no component: code %d", code)
	}
}
