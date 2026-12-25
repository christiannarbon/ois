package components

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/christiannarbon/ois/internal/spec"
)

// fake is a component that only knows its name, dependencies and whether it is enabled.
type fake struct {
	name    string
	deps    []string
	enabled bool
}

func (f *fake) Name() string                                     { return f.name }
func (f *fake) BaseNamespace() string                            { return f.name }
func (f *fake) DependsOn() []string                              { return f.deps }
func (f *fake) Enabled(*spec.Resolved) bool                      { return f.enabled }
func (f *fake) RequiredSecrets(RenderContext) []SecretSpec       { return nil }
func (f *fake) Render(RenderContext) ([]File, error)             { return nil, nil }
func (f *fake) Deploy(context.Context, Deployer) error           { return nil }
func (f *fake) Status(context.Context, Deployer) (Health, error) { return Health{Ready: true}, nil }

// testRegistry registers "name:dep1,dep2" entries, enabled unless the name ends in "!".
func testRegistry(t *testing.T, entries ...string) *registry {
	t.Helper()
	g := newRegistry()
	for _, e := range entries {
		name, deps, _ := strings.Cut(e, ":")
		f := &fake{name: strings.TrimSuffix(name, "!"), enabled: !strings.HasSuffix(name, "!")}
		if deps != "" {
			f.deps = strings.Split(deps, ",")
		}
		g.register(f)
	}
	return g
}

func names(cs []Component) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Name()
	}
	return out
}

func TestOrder(t *testing.T) {
	cases := []struct {
		name    string
		entries []string
		order   []string
		want    []string
	}{
		{"linear chain",
			[]string{"test-c:test-b", "test-b:test-a", "test-a"},
			[]string{"test-c", "test-a", "test-b"},
			[]string{"test-a", "test-b", "test-c"}},
		{"diamond",
			[]string{"test-top:test-left,test-right", "test-left:test-base", "test-right:test-base", "test-base"},
			[]string{"test-top", "test-right", "test-left", "test-base"},
			[]string{"test-base", "test-left", "test-right", "test-top"}},
		{"alphabetical ties",
			[]string{"test-z", "test-m", "test-a", "test-b:test-z"},
			[]string{"test-z", "test-b", "test-m", "test-a"},
			[]string{"test-a", "test-m", "test-z", "test-b"}},
		{"dependency outside the set is not added",
			[]string{"test-a", "test-b:test-a"},
			[]string{"test-b"},
			[]string{"test-b"}},
		{"empty", []string{"test-a"}, nil, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := testRegistry(t, c.entries...)
			for range 5 { // map iteration must not leak into the order
				got, err := g.order(c.order)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(names(got), c.want) {
					t.Fatalf("got %q, want %q", names(got), c.want)
				}
			}
		})
	}
}

func TestOrderErrors(t *testing.T) {
	cases := []struct {
		name    string
		entries []string
		order   []string
		wantErr string
	}{
		{"two-node cycle",
			[]string{"test-a:test-b", "test-b:test-a"}, []string{"test-a", "test-b"},
			"dependency cycle: test-a -> test-b -> test-a"},
		{"cycle behind a waiting component",
			[]string{"test-a:test-c", "test-c:test-d", "test-d:test-e", "test-e:test-c", "test-z"},
			[]string{"test-a", "test-c", "test-d", "test-e", "test-z"},
			"dependency cycle: test-c -> test-d -> test-e -> test-c"},
		{"self cycle",
			[]string{"test-a:test-a"}, []string{"test-a"},
			"dependency cycle: test-a -> test-a"},
		{"unknown dependency",
			[]string{"test-a:test-missing"}, []string{"test-a"},
			`component "test-a" depends on unknown component "test-missing"`},
		{"unknown name",
			[]string{"test-a"}, []string{"test-nope"},
			`unknown component "test-nope"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := testRegistry(t, c.entries...).order(c.order)
			if err == nil || err.Error() != c.wantErr {
				t.Fatalf("err %v, want %q", err, c.wantErr)
			}
		})
	}
}

func TestEnabled(t *testing.T) {
	g := testRegistry(t, "test-kafka:test-storage", "test-storage", "test-trino!:test-storage", "test-flink:test-kafka")
	got, err := g.enabled(&spec.Resolved{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"test-storage", "test-kafka", "test-flink"}; !slices.Equal(names(got), want) {
		t.Fatalf("got %q", names(got))
	}
}

func TestEnabledNeedsDisabled(t *testing.T) {
	g := testRegistry(t, "test-kafka:test-storage", "test-storage!")
	_, err := g.enabled(&spec.Resolved{})
	want := `component "test-kafka" needs "test-storage" — add "test-storage: {}" under components in ois.yaml`
	if err == nil || err.Error() != want {
		t.Fatalf("err %v, want %q", err, want)
	}
}

func TestRegister(t *testing.T) {
	g := testRegistry(t, "test-b", "test-a")
	if c, ok := g.get("test-a"); !ok || c.Name() != "test-a" {
		t.Fatal("get test-a")
	}
	if _, ok := g.get("test-nope"); ok {
		t.Fatal("found an unregistered component")
	}
	if got := names(g.all()); !slices.Equal(got, []string{"test-a", "test-b"}) {
		t.Fatalf("all %q", got)
	}
	defer func() {
		if r := recover(); r == nil || !strings.Contains(r.(string), `"test-a" registered twice`) {
			t.Fatalf("recover %v", r)
		}
	}()
	g.register(&fake{name: "test-a"})
}

// The package-level functions use the default registry, which only real components fill.
func TestDefaultRegistry(t *testing.T) {
	for _, c := range All() {
		if strings.HasPrefix(c.Name(), "test-") {
			t.Fatalf("test component %q leaked into the default registry", c.Name())
		}
		if got, ok := Get(c.Name()); !ok || got != c {
			t.Fatalf("Get(%q)", c.Name())
		}
	}
	var all []string
	for _, c := range All() {
		all = append(all, c.Name())
	}
	if _, err := Order(all); err != nil {
		t.Fatalf("registered components do not order: %v", err)
	}
	if _, err := Enabled(&spec.Resolved{Spec: &spec.Spec{}}); err != nil {
		t.Fatalf("enabled on an empty spec: %v", err)
	}
}

func TestReplaceAll(t *testing.T) {
	before := names(All())
	restore := ReplaceAll(&fake{name: "test-only"})
	if got := names(All()); !slices.Equal(got, []string{"test-only"}) {
		restore()
		t.Fatalf("replaced registry %q", got)
	}
	restore()
	if got := names(All()); !slices.Equal(got, before) || !slices.Contains(got, "storage") {
		t.Fatalf("restored registry %q, want %q", got, before)
	}
}
