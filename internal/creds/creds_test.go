package creds

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/christiannarbon/ois/internal/cluster"
	"github.com/christiannarbon/ois/internal/execx"
	"github.com/christiannarbon/ois/internal/kube"
	"github.com/christiannarbon/ois/internal/spec"
)

var (
	demo    = cluster.Target{Project: "demo", Profile: "dev", Kind: spec.TargetMinikube, Context: "ois-demo"}
	charset = regexp.MustCompile(`^[A-Za-z0-9]+$`)
)

const (
	applyCmd   = "kubectl --context ois-demo apply --server-side --field-manager=ois --force-conflicts -f -"
	getStorage = "kubectl --context ois-demo -n storage get secret ois-storage-credentials -o json"
)

func newStore(f *execx.Fake) *Store { return &Store{Kube: kube.New(f, demo)} }

func secretJSON(data map[string]string) execx.Result {
	enc := map[string]string{}
	for k, v := range data {
		enc[k] = base64.StdEncoding.EncodeToString([]byte(v))
	}
	b, _ := json.Marshal(map[string]any{"kind": "Secret", "data": enc})
	return execx.Result{Stdout: b}
}

func notFound(name string) error {
	return &execx.ExitError{Cmd: "kubectl", ExitCode: 1,
		Stderr: `Error from server (NotFound): secrets "` + name + `" not found`}
}

type applied struct {
	Kind     string
	Metadata struct {
		Name, Namespace string
		Labels          map[string]string
	}
	StringData map[string]string `json:"stringData"`
}

// applies decodes the stdin of every apply call, in order.
func applies(t *testing.T, f *execx.Fake) []applied {
	t.Helper()
	var out []applied
	for _, c := range f.Calls {
		if strings.Join(append([]string{c.Name}, c.Args...), " ") != applyCmd {
			continue
		}
		b, err := io.ReadAll(c.Stdin)
		if err != nil {
			t.Fatal(err)
		}
		var a applied
		if err := json.Unmarshal(b, &a); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

func storageSpec() SecretSpec {
	return SecretSpec{
		Label:     "S3 (root)",
		Namespace: "storage",
		Name:      SecretName("storage"),
		Keys:      []string{"access-key", "secret-key"},
		Generate:  map[string]int{"secret-key": 40},
		Fixed:     map[string]string{"access-key": "ois-admin"},
		Show:      true,
		Labels:    map[string]string{"app.kubernetes.io/component": "storage"},
	}
}

func TestSecretName(t *testing.T) {
	if got := SecretName("storage"); got != "ois-storage-credentials" {
		t.Fatalf("got %s", got)
	}
}

func TestRandom(t *testing.T) {
	a, b := Random(32), Random(32)
	if a == b {
		t.Fatalf("same value twice: %s", a)
	}
	for _, v := range []string{a, b} {
		if len(v) != 32 || !charset.MatchString(v) {
			t.Fatalf("bad value %q", v)
		}
	}
	if Random(0) != "" {
		t.Fatal("Random(0) should be empty")
	}
}

func TestEnsureCreatesMissingSecret(t *testing.T) {
	f := (&execx.Fake{}).On(getStorage, execx.Result{}, notFound("ois-storage-credentials"))
	sp := storageSpec()
	sp.Generate["extra"] = 16
	data, err := newStore(f).Ensure(context.Background(), "storage", sp, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := applies(t, f)
	if len(a) != 1 {
		t.Fatalf("%d applies, want 1", len(a))
	}
	got := a[0]
	if got.Kind != "Secret" || got.Metadata.Name != "ois-storage-credentials" || got.Metadata.Namespace != "storage" {
		t.Fatalf("got %+v", got.Metadata)
	}
	if got.Metadata.Labels["app.kubernetes.io/component"] != "storage" {
		t.Fatalf("labels %v", got.Metadata.Labels)
	}
	if got.StringData["access-key"] != "ois-admin" {
		t.Fatalf("fixed key %q", got.StringData["access-key"])
	}
	for key, n := range sp.Generate {
		v := got.StringData[key]
		if len(v) != n || !charset.MatchString(v) {
			t.Fatalf("%s = %q, want %d chars of [A-Za-z0-9]", key, v, n)
		}
	}
	if len(got.StringData) != 3 || !maps.Equal(data, got.StringData) {
		t.Fatalf("returned %v, applied %v", data, got.StringData)
	}
	if line := strings.Join(f.CommandLines(), "\n"); strings.Contains(line, data["secret-key"]) {
		t.Fatal("generated value on a command line")
	}
}

func TestEnsureNeverRegenerates(t *testing.T) {
	existing := map[string]string{"access-key": "someone", "secret-key": "keep-me"}
	f := (&execx.Fake{}).On(getStorage, secretJSON(existing), nil)
	data, err := newStore(f).Ensure(context.Background(), "storage", storageSpec(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(data, existing) {
		t.Fatalf("got %v", data)
	}
	if len(applies(t, f)) != 0 || len(f.Calls) != 1 {
		t.Fatalf("wrote although nothing was missing: %q", f.CommandLines())
	}
}

func TestEnsureAddsOnlyMissingKey(t *testing.T) {
	existing := map[string]string{"secret-key": "keep-me", "unrelated": "x"}
	f := (&execx.Fake{}).On(getStorage, secretJSON(existing), nil)
	data, err := newStore(f).Ensure(context.Background(), "storage", storageSpec(), nil)
	if err != nil {
		t.Fatal(err)
	}
	a := applies(t, f)
	if len(a) != 1 {
		t.Fatalf("%d applies", len(a))
	}
	want := map[string]string{"access-key": "ois-admin", "secret-key": "keep-me", "unrelated": "x"}
	if !maps.Equal(a[0].StringData, want) || !maps.Equal(data, want) {
		t.Fatalf("applied %v, returned %v", a[0].StringData, data)
	}
}

func TestEnsureCopyFromWithKeyMap(t *testing.T) {
	const getSrc = "kubectl --context ois-demo -n lake-storage get secret ois-storage-credentials -o json"
	const getDst = "kubectl --context ois-demo -n lake-ingestion get secret ois-kafka-s3 -o json"
	f := (&execx.Fake{}).
		On(getDst, secretJSON(map[string]string{"RUSTFS_SECRET_KEY": "already"}), nil).
		On(getSrc, secretJSON(map[string]string{"access-key": "ak", "secret-key": "sk"}), nil)
	sp := SecretSpec{
		Namespace: "ingestion",
		Name:      "ois-kafka-s3",
		Keys:      []string{"RUSTFS_ACCESS_KEY", "RUSTFS_SECRET_KEY"},
		CopyFrom: &SecretRef{Namespace: "storage", Name: "ois-storage-credentials",
			KeyMap: map[string]string{"RUSTFS_ACCESS_KEY": "access-key", "RUSTFS_SECRET_KEY": "secret-key"}},
	}
	prefix := func(base string) string { return "lake-" + base }
	data, err := newStore(f).Ensure(context.Background(), "lake-ingestion", sp, prefix)
	if err != nil {
		t.Fatal(err)
	}
	// A copy follows its source: the stale value is replaced.
	want := map[string]string{"RUSTFS_ACCESS_KEY": "ak", "RUSTFS_SECRET_KEY": "sk"}
	a := applies(t, f)
	if len(a) != 1 || !maps.Equal(a[0].StringData, want) || !maps.Equal(data, want) {
		t.Fatalf("applies %+v, returned %v", a, data)
	}
	if a[0].Metadata.Namespace != "lake-ingestion" {
		t.Fatalf("namespace %s", a[0].Metadata.Namespace)
	}
	if got := f.CommandLines(); !slices.Equal(got, []string{getDst, getSrc, applyCmd}) {
		t.Fatalf("calls %q", got)
	}
}

func TestEnsureCopyFromSameNames(t *testing.T) {
	const getSrc = "kubectl --context ois-demo -n storage get secret ois-storage-credentials -o json"
	f := (&execx.Fake{}).
		On("kubectl --context ois-demo -n processing get secret", execx.Result{}, notFound("ois-flink-s3")).
		On(getSrc, secretJSON(map[string]string{"access-key": "ak", "secret-key": "sk", "other": "no"}), nil)
	sp := SecretSpec{
		Namespace: "processing", Name: "ois-flink-s3",
		Keys:     []string{"access-key", "secret-key", "region"},
		Fixed:    map[string]string{"region": "us-east-1"},
		CopyFrom: &SecretRef{Namespace: "storage", Name: "ois-storage-credentials"},
	}
	data, err := newStore(f).Ensure(context.Background(), "processing", sp, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"access-key": "ak", "secret-key": "sk", "region": "us-east-1"}
	if !maps.Equal(data, want) {
		t.Fatalf("got %v", data)
	}
}

// A copy that matches its source is not rewritten; the source is still read to compare.
func TestEnsureCopyUpToDate(t *testing.T) {
	const getSrc = "kubectl --context ois-demo -n storage get secret ois-storage-credentials -o json"
	const getDst = "kubectl --context ois-demo -n processing get secret ois-flink-s3 -o json"
	same := map[string]string{"access-key": "ak", "secret-key": "sk"}
	f := (&execx.Fake{}).On(getDst, secretJSON(same), nil).On(getSrc, secretJSON(same), nil)
	sp := SecretSpec{
		Namespace: "processing", Name: "ois-flink-s3", Keys: []string{"access-key", "secret-key"},
		CopyFrom: &SecretRef{Namespace: "storage", Name: "ois-storage-credentials"},
	}
	if _, err := newStore(f).Ensure(context.Background(), "processing", sp, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.CommandLines(); !slices.Equal(got, []string{getDst, getSrc}) {
		t.Fatalf("calls %q", got)
	}
}

func TestEnsureErrors(t *testing.T) {
	boom := errors.New("forbidden")
	cases := []struct {
		name    string
		sp      SecretSpec
		rules   map[string]execx.Result
		errs    map[string]error
		wantErr string
	}{
		{name: "provided by another component, missing",
			sp:      SecretSpec{Namespace: "query", Name: "ois-catalog-trino", Keys: []string{"client-id"}},
			errs:    map[string]error{"kubectl": notFound("ois-catalog-trino")},
			wantErr: "Secret query/ois-catalog-trino is created by another component — deploy it first"},
		{name: "copy source missing",
			sp: SecretSpec{Namespace: "processing", Name: "ois-flink-s3", Keys: []string{"access-key"},
				CopyFrom: &SecretRef{Namespace: "storage", Name: "ois-storage-credentials"}},
			errs:    map[string]error{"kubectl": notFound("x")},
			wantErr: `Secret storage/ois-storage-credentials not found — run "ois deploy storage" first`},
		{name: "copy source lacks a key",
			sp: SecretSpec{Namespace: "processing", Name: "ois-flink-s3", Keys: []string{"access-key"},
				CopyFrom: &SecretRef{Namespace: "storage", Name: "ois-storage-credentials"}},
			rules: map[string]execx.Result{
				"kubectl --context ois-demo -n storage get secret": secretJSON(map[string]string{"secret-key": "sk"})},
			errs:    map[string]error{"kubectl --context ois-demo -n processing get secret": notFound("ois-flink-s3")},
			wantErr: `Secret storage/ois-storage-credentials has no key "access-key"`},
		{name: "a listed key nothing provides",
			sp: SecretSpec{Namespace: "storage", Name: "ois-storage-credentials", Keys: []string{"access-key", "token"},
				Generate: map[string]int{"access-key": 8}},
			errs:    map[string]error{"kubectl": notFound("x")},
			wantErr: `nothing provides key "token"`},
		{name: "read error",
			sp:      storageSpec(),
			errs:    map[string]error{"kubectl": boom},
			wantErr: "forbidden"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := &execx.Fake{}
			for p, e := range c.errs {
				f.On(p, execx.Result{}, e)
			}
			for p, r := range c.rules {
				f.On(p, r, nil)
			}
			_, err := newStore(f).Ensure(context.Background(), c.sp.Namespace, c.sp, nil)
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("err %v, want %q", err, c.wantErr)
			}
			if len(applies(t, f)) != 0 {
				t.Fatal("wrote after an error")
			}
		})
	}
}

func TestEnsureProvidedElsewherePresent(t *testing.T) {
	existing := map[string]string{"client-id": "trino", "client-secret": "s"}
	f := (&execx.Fake{}).On("kubectl", secretJSON(existing), nil)
	sp := SecretSpec{Namespace: "query", Name: "ois-catalog-trino", Keys: []string{"client-id", "client-secret"}}
	data, err := newStore(f).Ensure(context.Background(), "query", sp, nil)
	if err != nil || !maps.Equal(data, existing) || len(f.Calls) != 1 {
		t.Fatalf("data %v, err %v, calls %q", data, err, f.CommandLines())
	}
}

func TestCheck(t *testing.T) {
	cases := []struct {
		name string
		res  execx.Result
		err  error
		want []string
	}{
		{"one key missing", secretJSON(map[string]string{"secret-key": "very-secret"}), nil, []string{"access-key"}},
		{"all present", secretJSON(map[string]string{"access-key": "a", "secret-key": "b"}), nil, nil},
		{"secret missing", execx.Result{}, notFound("ois-storage-credentials"), []string{"access-key", "secret-key"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := (&execx.Fake{}).On(getStorage, c.res, c.err)
			missing, err := newStore(f).Check(context.Background(), "storage", storageSpec())
			if err != nil || !slices.Equal(missing, c.want) {
				t.Fatalf("missing %q, err %v", missing, err)
			}
			if strings.Contains(strings.Join(missing, " "), "very-secret") || len(applies(t, f)) != 0 {
				t.Fatal("Check leaked a value or wrote")
			}
		})
	}
}

func TestGet(t *testing.T) {
	f := (&execx.Fake{}).On("kubectl", execx.Result{}, notFound("x"))
	cases := map[string]string{
		"ois-storage-credentials": `Secret storage/ois-storage-credentials not found — run "ois deploy storage" first`,
		"ois-catalog-trino":       `run "ois deploy catalog" first`,
		"lakehouse-s3":            "deploy the component that creates it first",
	}
	for name, want := range cases {
		if _, err := newStore(f).Get(context.Background(), "storage", name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err %v, want %q", name, err, want)
		}
	}
}

func TestCopyTo(t *testing.T) {
	src := map[string]string{"access-key": "ak-7Qz", "secret-key": "sk-9Wx", "extra": "ex-3Pv"}
	cases := []struct {
		name string
		keys []string
		want map[string]string
	}{
		{"all keys", nil, src},
		{"some keys", []string{"access-key"}, map[string]string{"access-key": "ak-7Qz"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := (&execx.Fake{}).On(getStorage, secretJSON(src), nil)
			if err := newStore(f).CopyTo(context.Background(), "storage", "ois-storage-credentials",
				"processing", "ois-flink-s3", c.keys...); err != nil {
				t.Fatal(err)
			}
			getNS := "kubectl --context ois-demo get namespace processing -o json"
			if got := f.CommandLines(); !slices.Equal(got, []string{getStorage, getNS, applyCmd, applyCmd}) {
				t.Fatalf("calls %q", got)
			}
			a := applies(t, f)
			if a[0].Kind != "Namespace" || a[0].Metadata.Name != "processing" {
				t.Fatalf("first apply should ensure the namespace: %+v", a[0])
			}
			s := a[1]
			if s.Kind != "Secret" || s.Metadata.Namespace != "processing" || s.Metadata.Name != "ois-flink-s3" ||
				s.Metadata.Labels[CopiedFromLabel] != "storage.ois-storage-credentials" || !maps.Equal(s.StringData, c.want) {
				t.Fatalf("got %+v", s)
			}
			for _, v := range src {
				if slices.ContainsFunc(f.CommandLines(), func(l string) bool { return strings.Contains(l, v) }) {
					t.Fatalf("value %q on a command line", v)
				}
			}
		})
	}
}

func TestCopyMapped(t *testing.T) {
	const getCat = "kubectl --context ois-demo -n catalog get secret ois-catalog-principals -o json"
	f := (&execx.Fake{}).On(getCat, secretJSON(map[string]string{"flink-id": "id", "flink-secret": "rotated"}), nil)
	err := newStore(f).CopyMapped(context.Background(), "catalog", "ois-catalog-principals", "processing", "ois-catalog-flink",
		map[string]string{"client-id": "flink-id", "client-secret": "flink-secret"})
	if err != nil {
		t.Fatal(err)
	}
	a := applies(t, f)
	if len(a) != 2 || a[0].Kind != "Namespace" {
		t.Fatalf("applies %+v", a)
	}
	if want := map[string]string{"client-id": "id", "client-secret": "rotated"}; !maps.Equal(a[1].StringData, want) {
		t.Fatalf("got %v", a[1].StringData)
	}
	if a[1].Metadata.Labels[CopiedFromLabel] != "catalog.ois-catalog-principals" {
		t.Fatalf("labels %v", a[1].Metadata.Labels)
	}

	f = (&execx.Fake{}).On(getCat, secretJSON(map[string]string{"flink-id": "id"}), nil)
	err = newStore(f).CopyMapped(context.Background(), "catalog", "ois-catalog-principals", "processing", "ois-catalog-flink",
		map[string]string{"client-secret": "flink-secret"})
	if err == nil || !strings.Contains(err.Error(), `has no key "flink-secret"`) || len(applies(t, f)) != 0 {
		t.Fatalf("err %v, calls %q", err, f.CommandLines())
	}
}
