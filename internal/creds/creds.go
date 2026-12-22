// Package creds keeps generated credentials in Kubernetes Secrets. A value is generated
// once and then read back on every deploy; nothing here ever regenerates an existing key.
//
// In dry run GetSecret always reports "not found", so Ensure generates values and applies
// them. The dry-run runner prints only the apply command, never stdin, so no value shows.
package creds

import (
	"context"
	"crypto/rand"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"

	"github.com/christiannarbon/ois/internal/kube"
)

// SecretName is the Secret holding a component's own credentials.
func SecretName(component string) string { return "ois-" + component + "-credentials" }

// CopiedFromLabel marks a Secret copied from another one, as <namespace>.<name>.
const CopiedFromLabel = "ois/copied-from"

const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// Random returns n characters from [A-Za-z0-9] using crypto/rand, so values are safe in
// URLs, env vars and Helm values.
func Random(n int) string {
	b := make([]byte, n)
	limit := big.NewInt(int64(len(alphabet)))
	for i := range b {
		j, err := rand.Int(rand.Reader, limit)
		if err != nil {
			panic(fmt.Sprintf("crypto/rand: %v", err))
		}
		b[i] = alphabet[j.Int64()]
	}
	return string(b)
}

// SecretRef names a Secret; Namespace is the BASE namespace (no profile prefix).
type SecretRef struct {
	Namespace string
	Name      string
	// KeyMap renames keys when copying: target key -> source key. Empty = same names.
	KeyMap map[string]string
}

// SecretSpec describes one Secret a component reads (Component.RequiredSecrets).
// Namespace is the BASE namespace; callers pass the prefixed one to Ensure via ns.
type SecretSpec struct {
	Label     string            // shown by `ois creds` / `ois secrets list`, e.g. "S3 (root)"
	Namespace string            // base namespace
	Name      string            // usually SecretName(component)
	Keys      []string          // keys consumers read, in display order
	Generate  map[string]int    // generate mode: key -> length of a random value if missing
	Fixed     map[string]string // generate mode: key -> fixed non-secret value (a username)
	CopyFrom  *SecretRef        // generate mode: copy these keys from another Secret
	Show      bool              // printed by `ois creds <component>`
	Labels    map[string]string
}

// ProvidedElsewhere reports a spec with nothing to generate, fix or copy: another
// component writes this Secret at its own deploy time.
func (sp SecretSpec) ProvidedElsewhere() bool {
	return len(sp.Generate) == 0 && len(sp.Fixed) == 0 && sp.CopyFrom == nil
}

type Store struct{ Kube *kube.Client }

// Ensure returns the Secret's data, creating the Secret or adding missing keys.
// ns is the real (prefixed) namespace of sp. Generated and Fixed keys are filled in and,
// once they exist, never changed. With CopyFrom, the listed keys are copied (renamed
// through KeyMap) from the source Secret in the real namespace of CopyFrom.Namespace,
// which must exist; copies always follow the source, so they are rewritten when it
// changed. Only writes when something was missing or a copy was stale.
func (s *Store) Ensure(ctx context.Context, ns string, sp SecretSpec, prefix func(base string) string) (map[string]string, error) {
	existing, found, err := s.Kube.GetSecret(ctx, ns, sp.Name)
	if err != nil {
		return nil, err
	}
	if sp.ProvidedElsewhere() {
		if !found {
			return nil, fmt.Errorf("Secret %s/%s is created by another component — deploy it first", ns, sp.Name)
		}
		return existing, nil
	}

	data := maps.Clone(existing)
	if data == nil {
		data = map[string]string{}
	}
	changed := false
	fill := func(key, value string) {
		if _, ok := data[key]; !ok {
			data[key] = value
			changed = true
		}
	}
	for _, key := range slices.Sorted(maps.Keys(sp.Fixed)) {
		fill(key, sp.Fixed[key])
	}
	for _, key := range slices.Sorted(maps.Keys(sp.Generate)) {
		if _, ok := data[key]; !ok {
			fill(key, Random(sp.Generate[key]))
		}
	}
	if sp.CopyFrom != nil {
		copied, err := s.copied(ctx, sp, prefix)
		if err != nil {
			return nil, err
		}
		for key, v := range copied {
			if old, ok := data[key]; !ok || old != v {
				data[key] = v
				changed = true
			}
		}
	}
	for _, key := range sp.Keys {
		if _, ok := data[key]; !ok {
			return nil, fmt.Errorf("Secret %s/%s: nothing provides key %q", ns, sp.Name, key)
		}
	}
	if !changed {
		return data, nil
	}
	if err := s.Kube.ApplySecret(ctx, ns, sp.Name, data, sp.Labels); err != nil {
		return nil, err
	}
	return data, nil
}

// copied reads the source and returns every key sp copies from it. Targets are the
// KeyMap's keys, or, without a KeyMap, every key in sp.Keys that Generate and Fixed do
// not provide, under the same name.
func (s *Store) copied(ctx context.Context, sp SecretSpec, prefix func(string) string) (map[string]string, error) {
	keyMap := sp.CopyFrom.KeyMap
	if len(keyMap) == 0 {
		keyMap = map[string]string{}
		for _, key := range sp.Keys {
			if _, gen := sp.Generate[key]; !gen {
				if _, fixed := sp.Fixed[key]; !fixed {
					keyMap[key] = key
				}
			}
		}
	}
	if len(keyMap) == 0 {
		return nil, nil
	}
	srcNS := sp.CopyFrom.Namespace
	if prefix != nil {
		srcNS = prefix(srcNS)
	}
	src, err := s.Get(ctx, srcNS, sp.CopyFrom.Name)
	if err != nil {
		return nil, err
	}
	return pick(src, srcNS, sp.CopyFrom.Name, keyMap)
}

// pick returns target -> src[source] for every entry of keyMap.
func pick(src map[string]string, ns, name string, keyMap map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(keyMap))
	for _, target := range slices.Sorted(maps.Keys(keyMap)) {
		v, ok := src[keyMap[target]]
		if !ok {
			return nil, fmt.Errorf("Secret %s/%s has no key %q", ns, name, keyMap[target])
		}
		out[target] = v
	}
	return out, nil
}

// Check reports which of sp.Keys are missing (secrets: existing mode). It never returns
// values.
func (s *Store) Check(ctx context.Context, ns string, sp SecretSpec) (missing []string, err error) {
	data, found, err := s.Kube.GetSecret(ctx, ns, sp.Name)
	if err != nil {
		return nil, err
	}
	for _, key := range sp.Keys {
		if _, ok := data[key]; !found || !ok {
			missing = append(missing, key)
		}
	}
	return missing, nil
}

// Get returns the Secret's data; a missing Secret is an error that says which
// component to deploy first.
func (s *Store) Get(ctx context.Context, ns, name string) (map[string]string, error) {
	data, found, err := s.Kube.GetSecret(ctx, ns, name)
	if err != nil {
		return nil, err
	}
	if !found {
		if c := ownerOf(name); c != "" {
			return nil, fmt.Errorf("Secret %s/%s not found — run \"ois deploy %s\" first", ns, name, c)
		}
		return nil, fmt.Errorf("Secret %s/%s not found — deploy the component that creates it first", ns, name)
	}
	return data, nil
}

// ownerOf reads the component from an ois Secret name: ois-<component>-<suffix>.
func ownerOf(name string) string {
	rest, ok := strings.CutPrefix(name, "ois-")
	if !ok {
		return ""
	}
	c, _, ok := strings.Cut(rest, "-")
	if !ok {
		return ""
	}
	return c
}

// CopyTo writes data as Secret toName in toNS (create or update), labelled with
// ois/copied-from=<fromNS>.<fromName>. With no keys it copies every key.
func (s *Store) CopyTo(ctx context.Context, fromNS, fromName, toNS, toName string, keys ...string) error {
	keyMap := map[string]string{}
	if len(keys) == 0 {
		src, err := s.Get(ctx, fromNS, fromName)
		if err != nil {
			return err
		}
		for key := range src {
			keyMap[key] = key
		}
		return s.write(ctx, src, fromNS, fromName, toNS, toName, keyMap)
	}
	for _, key := range keys {
		keyMap[key] = key
	}
	return s.CopyMapped(ctx, fromNS, fromName, toNS, toName, keyMap)
}

// CopyMapped is CopyTo with key renames (target key -> source key) and it ALWAYS
// overwrites the target keys — for values another component rotates at deploy time
// (e.g. catalog principals delivered into engine namespaces). Ensures toNS exists.
func (s *Store) CopyMapped(ctx context.Context, fromNS, fromName, toNS, toName string, keyMap map[string]string) error {
	src, err := s.Get(ctx, fromNS, fromName)
	if err != nil {
		return err
	}
	return s.write(ctx, src, fromNS, fromName, toNS, toName, keyMap)
}

func (s *Store) write(ctx context.Context, src map[string]string, fromNS, fromName, toNS, toName string, keyMap map[string]string) error {
	data, err := pick(src, fromNS, fromName, keyMap)
	if err != nil {
		return err
	}
	if err := s.Kube.EnsureNamespace(ctx, toNS); err != nil {
		return err
	}
	return s.Kube.ApplySecret(ctx, toNS, toName, data, map[string]string{CopiedFromLabel: fromNS + "." + fromName})
}
