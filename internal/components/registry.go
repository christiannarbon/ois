package components

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/christiannarbon/ois/internal/spec"
)

type registry struct{ byName map[string]Component }

func newRegistry() *registry { return &registry{byName: map[string]Component{}} }

// defaultRegistry holds the components registered from init(). Tests use their own.
var defaultRegistry = newRegistry()

// Register adds a component. Call from init(). Duplicate names panic.
func Register(c Component) { defaultRegistry.register(c) }

// ReplaceAll swaps the registered components for cs and returns a function that restores
// them. Only tests call it, to run commands against fake components.
func ReplaceAll(cs ...Component) (restore func()) {
	prev := defaultRegistry
	defaultRegistry = newRegistry()
	for _, c := range cs {
		defaultRegistry.register(c)
	}
	return func() { defaultRegistry = prev }
}

// Get returns a registered component.
func Get(name string) (Component, bool) { return defaultRegistry.get(name) }

// All returns every registered component sorted by name.
func All() []Component { return defaultRegistry.all() }

// Order returns the named components topologically sorted by DependsOn (ties broken
// alphabetically). Unknown names, unknown dependencies and cycles are errors; a cycle
// error lists the cycle: "dependency cycle: a -> b -> a".
func Order(names []string) ([]Component, error) { return defaultRegistry.order(names) }

// Enabled returns the spec's enabled components in install order. An enabled component
// whose dependency is disabled is an error:
//
//	component "kafka" needs "storage" — add "storage: {}" under components in ois.yaml
func Enabled(r *spec.Resolved) ([]Component, error) { return defaultRegistry.enabled(r) }

func (g *registry) register(c Component) {
	name := c.Name()
	if _, dup := g.byName[name]; dup {
		panic(fmt.Sprintf("component %q registered twice", name))
	}
	g.byName[name] = c
}

func (g *registry) get(name string) (Component, bool) {
	c, ok := g.byName[name]
	return c, ok
}

func (g *registry) all() []Component {
	out := make([]Component, 0, len(g.byName))
	for _, name := range slices.Sorted(maps.Keys(g.byName)) {
		out = append(out, g.byName[name])
	}
	return out
}

func (g *registry) order(names []string) ([]Component, error) {
	in := map[string]bool{}
	for _, name := range names {
		c, ok := g.byName[name]
		if !ok {
			return nil, fmt.Errorf("unknown component %q", name)
		}
		for _, dep := range c.DependsOn() {
			if _, ok := g.byName[dep]; !ok {
				return nil, fmt.Errorf("component %q depends on unknown component %q", name, dep)
			}
		}
		in[name] = true
	}

	// Kahn's algorithm, always taking the alphabetically first ready component.
	waiting := map[string]int{}
	for name := range in {
		for _, dep := range g.byName[name].DependsOn() {
			if in[dep] {
				waiting[name]++
			}
		}
	}
	var out []Component
	done := map[string]bool{}
	for len(out) < len(in) {
		next := ""
		for _, name := range slices.Sorted(maps.Keys(in)) {
			if !done[name] && waiting[name] == 0 {
				next = name
				break
			}
		}
		if next == "" {
			return nil, fmt.Errorf("dependency cycle: %s", g.cycle(in, done))
		}
		done[next] = true
		out = append(out, g.byName[next])
		for name := range in {
			if !done[name] && slices.Contains(g.byName[name].DependsOn(), next) {
				waiting[name]--
			}
		}
	}
	return out, nil
}

// cycle walks dependencies among the components that could not be ordered, always taking
// the alphabetically first, until a component repeats. Each of them still waits on another,
// so the walk must loop.
func (g *registry) cycle(in, done map[string]bool) string {
	var path []string
	seen := map[string]int{}
	cur := ""
	for _, name := range slices.Sorted(maps.Keys(in)) {
		if !done[name] {
			cur = name
			break
		}
	}
	for {
		if i, ok := seen[cur]; ok {
			return strings.Join(append(path[i:], cur), " -> ")
		}
		seen[cur] = len(path)
		path = append(path, cur)
		deps := slices.Clone(g.byName[cur].DependsOn())
		slices.Sort(deps)
		for _, dep := range deps {
			if in[dep] && !done[dep] {
				cur = dep
				break
			}
		}
	}
}

func (g *registry) enabled(r *spec.Resolved) ([]Component, error) {
	var names []string
	for _, c := range g.all() {
		if c.Enabled(r) {
			names = append(names, c.Name())
		}
	}
	for _, name := range names {
		for _, dep := range g.byName[name].DependsOn() {
			if d, ok := g.byName[dep]; ok && !d.Enabled(r) {
				return nil, fmt.Errorf("component %q needs %q — add \"%s: {}\" under components in ois.yaml", name, dep, dep)
			}
		}
	}
	return g.order(names)
}
