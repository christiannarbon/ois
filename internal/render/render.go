// Package render holds the template helpers every component's manifests use.
package render

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"text/template"

	"gopkg.in/yaml.v3"
)

// Execute renders a text/template with the shared FuncMap and strict missing-key errors
// (Option("missingkey=error")).
func Execute(name, tmpl string, data any) ([]byte, error) {
	t, err := template.New(name).Funcs(FuncMap()).Option("missingkey=error").Parse(tmpl)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// FuncMap: toYAML (block), toYAMLInline (flow style, one line), quote, indent,
// nindent, sha256 (hex of a string), labels (standard labels below).
func FuncMap() template.FuncMap {
	return template.FuncMap{
		"toYAML":       toYAML,
		"toYAMLInline": toYAMLInline,
		"quote":        strconv.Quote,
		"indent":       indent,
		"nindent":      func(n int, s string) string { return "\n" + indent(n, s) },
		"sha256":       sha256Hex,
		"labels":       Labels,
	}
}

// Labels returns app.kubernetes.io/managed-by=ois, app.kubernetes.io/part-of=<project>,
// app.kubernetes.io/component=<component> — on every resource ois renders.
func Labels(project, component string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/managed-by": "ois",
		"app.kubernetes.io/part-of":    project,
		"app.kubernetes.io/component":  component,
	}
}

// toYAML renders v as block YAML without the trailing newline, ready for nindent.
func toYAML(v any) (string, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// toYAMLInline renders v in flow style on one line, e.g. {cpu: 50m, memory: 128Mi}.
func toYAMLInline(v any) (string, error) {
	var n yaml.Node
	if err := n.Encode(v); err != nil {
		return "", err
	}
	flow(&n)
	b, err := yaml.Marshal(&n)
	if err != nil {
		return "", err
	}
	out := strings.TrimSuffix(string(b), "\n")
	if strings.Contains(out, "\n") {
		return "", fmt.Errorf("toYAMLInline: value does not fit on one line")
	}
	return out, nil
}

func flow(n *yaml.Node) {
	if n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode {
		n.Style = yaml.FlowStyle
	}
	for _, c := range n.Content {
		flow(c)
	}
}

// indent prefixes every non-empty line of s with n spaces.
func indent(n int, s string) string {
	pad := strings.Repeat(" ", n)
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if l != "" {
			lines[i] = pad + l
		}
	}
	return strings.Join(lines, "\n")
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
