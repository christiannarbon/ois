package render

import (
	"strings"
	"testing"
)

func TestExecute(t *testing.T) {
	tmpl := `name: {{ .name | quote }}
labels: {{ labels "demo" "storage" | toYAMLInline }}
resources: {{- toYAML .res | nindent 2 }}
hash: {{ sha256 "abc" }}
block:
{{ indent 4 "a: 1\nb: 2" }}
`
	data := map[string]any{
		"name": "rustfs",
		"res":  map[string]any{"requests": map[string]any{"cpu": "50m", "memory": "128Mi"}},
	}
	got, err := Execute("t", tmpl, data)
	if err != nil {
		t.Fatal(err)
	}
	want := `name: "rustfs"
labels: {app.kubernetes.io/component: storage, app.kubernetes.io/managed-by: ois, app.kubernetes.io/part-of: demo}
resources:
  requests:
    cpu: 50m
    memory: 128Mi
hash: ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad
block:
    a: 1
    b: 2
`
	if string(got) != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestToYAMLInline(t *testing.T) {
	got, err := toYAMLInline(map[string]any{"requests": map[string]any{"cpu": "50m"}, "args": []string{"a", "b"}})
	if err != nil {
		t.Fatal(err)
	}
	if got != "{args: [a, b], requests: {cpu: 50m}}" || strings.Contains(got, "\n") {
		t.Fatalf("got %q", got)
	}
}

func TestExecuteMissingKey(t *testing.T) {
	_, err := Execute("t", "{{ .missing }}", map[string]any{"present": 1})
	if err == nil || !strings.Contains(err.Error(), `map has no entry for key "missing"`) {
		t.Fatalf("err %v", err)
	}
	if _, err := Execute("t", "{{ .Nope }}", struct{ Yes int }{}); err == nil {
		t.Fatal("missing struct field rendered")
	}
}

func TestLabels(t *testing.T) {
	l := Labels("demo", "storage")
	if len(l) != 3 || l["app.kubernetes.io/managed-by"] != "ois" || l["app.kubernetes.io/part-of"] != "demo" ||
		l["app.kubernetes.io/component"] != "storage" {
		t.Fatalf("labels %v", l)
	}
}
