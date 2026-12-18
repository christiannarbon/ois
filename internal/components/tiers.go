package components

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"

	"gopkg.in/yaml.v3"

	assets "github.com/christiannarbon/ois/components"
)

// assetFS is the embedded components/ tree; tests swap it for a fake.
var assetFS fs.FS = assets.FS

// HelmValues returns the static values and the `helm:` subtree of the active tier file
// as rendered files, in the order Helm must apply them:
//
//	<name>/values.yaml, <name>/values-<tier>.yaml
//
// A component appends its spec-derived values as <name>/values-spec.yaml (always last).
// A component without a chart (no values.yaml) gets only the tier file, or nothing.
func HelmValues(rc RenderContext, name string) ([]File, error) {
	var out []File
	values, err := fs.ReadFile(assetFS, name+"/values.yaml")
	switch {
	case err == nil:
		out = append(out, File{Path: name + "/values.yaml", Kind: KindHelmValues, Content: values})
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	helm, _, err := tierFile(rc, name)
	if err != nil {
		return nil, err
	}
	if helm != nil {
		b, err := encodeYAML(helm)
		if err != nil {
			return nil, fmt.Errorf("%s: helm: %w", tierPath(rc, name), err)
		}
		out = append(out, File{Path: name + "/values-" + rc.Tier() + ".yaml", Kind: KindHelmValues, Content: b})
	}
	return out, nil
}

// TierValues returns the `manifests:` subtree of components/<name>/tiers/<tier>.yaml,
// passed to the component's own templates as .Tier (e.g. a plain StatefulSet's resources).
func TierValues(rc RenderContext, name string) (map[string]any, error) {
	_, manifests, err := tierFile(rc, name)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if manifests != nil {
		if err := manifests.Decode(&out); err != nil {
			return nil, fmt.Errorf("%s: manifests: %w", tierPath(rc, name), err)
		}
	}
	return out, nil
}

func tierPath(rc RenderContext, name string) string {
	return "components/" + name + "/tiers/" + rc.Tier() + ".yaml"
}

// tierFile reads the active tier file and returns its `helm:` and `manifests:` nodes
// (nil when absent). Any other top-level key is an error.
func tierFile(rc RenderContext, name string) (helm, manifests *yaml.Node, err error) {
	path := tierPath(rc, name)
	b, err := fs.ReadFile(assetFS, name+"/tiers/"+rc.Tier()+".yaml")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("component %q has no tier file %s", name, path)
	}
	if err != nil {
		return nil, nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(doc.Content) == 0 {
		return nil, nil, nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, nil, fmt.Errorf("%s: want a mapping with helm: and/or manifests:", path)
	}
	for i := 0; i < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if value.Tag == "!!null" || value.Kind == yaml.MappingNode && len(value.Content) == 0 {
			value = nil
		} else if value.Kind != yaml.MappingNode {
			return nil, nil, fmt.Errorf("%s:%d: %s: want a mapping", path, key.Line, key.Value)
		}
		switch key.Value {
		case "helm":
			helm = value
		case "manifests":
			manifests = value
		default:
			return nil, nil, fmt.Errorf("%s:%d: unknown key %q (want helm or manifests)", path, key.Line, key.Value)
		}
	}
	return helm, manifests, nil
}

func encodeYAML(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
