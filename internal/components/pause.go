package components

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const (
	managedByLabel = "app.kubernetes.io/managed-by"
	partOfLabel    = "app.kubernetes.io/part-of"
)

// Pause pauses one component: Pauser if implemented, otherwise the generic scale-down.
// It returns how many workloads the generic path scaled to zero (0 with a Pauser).
func Pause(ctx context.Context, c Component, d Deployer) (int, error) {
	if p, ok := c.(Pauser); ok {
		return 0, p.Pause(ctx, d)
	}
	ns := d.Namespace(c.BaseNamespace())
	ws, err := ownedWorkloads(ctx, d, ns)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, w := range ws {
		if w.paused() {
			continue
		}
		if err := d.Kube().Annotate(ctx, ns, w.resource(), PausedReplicasAnnotation, strconv.Itoa(w.replicas())); err != nil {
			return n, err
		}
		if err := d.Kube().Scale(ctx, ns, w.resource(), 0); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// Resume reverses Pause. It returns how many workloads the generic path scaled back up.
func Resume(ctx context.Context, c Component, d Deployer) (int, error) {
	if p, ok := c.(Pauser); ok {
		return 0, p.Resume(ctx, d)
	}
	ns := d.Namespace(c.BaseNamespace())
	ws, err := ownedWorkloads(ctx, d, ns)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, w := range ws {
		if !w.paused() {
			continue
		}
		replicas, err := strconv.Atoi(w.Metadata.Annotations[PausedReplicasAnnotation])
		if err != nil || replicas < 0 {
			return n, fmt.Errorf("%s in namespace %s: bad %s annotation %q",
				w.resource(), ns, PausedReplicasAnnotation, w.Metadata.Annotations[PausedReplicasAnnotation])
		}
		if err := d.Kube().Scale(ctx, ns, w.resource(), replicas); err != nil {
			return n, err
		}
		if err := d.Kube().RemoveAnnotation(ctx, ns, w.resource(), PausedReplicasAnnotation); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// IsPaused reports the paused state: Pauser.Paused, or "every Deployment/StatefulSet in
// the namespace carries the annotation" for the generic case (false if there are none).
func IsPaused(ctx context.Context, c Component, d Deployer) (bool, error) {
	if p, ok := c.(Pauser); ok {
		return p.Paused(ctx, d)
	}
	ws, err := workloads(ctx, d, d.Namespace(c.BaseNamespace()))
	if err != nil || len(ws) == 0 {
		return false, err
	}
	for _, w := range ws {
		if !w.paused() {
			return false, nil
		}
	}
	return true, nil
}

type workload struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name        string            `json:"name"`
		Annotations map[string]string `json:"annotations"`
	} `json:"metadata"`
	Spec struct {
		Replicas *int `json:"replicas"`
	} `json:"spec"`
}

func (w workload) resource() string { return strings.ToLower(w.Kind) + "/" + w.Metadata.Name }

func (w workload) paused() bool {
	_, ok := w.Metadata.Annotations[PausedReplicasAnnotation]
	return ok
}

// replicas is spec.replicas, which Kubernetes defaults to 1 when unset.
func (w workload) replicas() int {
	if w.Spec.Replicas == nil {
		return 1
	}
	return *w.Spec.Replicas
}

// ownedWorkloads refuses a namespace that ois did not create for this project. A missing
// namespace (or a dry run) has nothing to scale.
func ownedWorkloads(ctx context.Context, d Deployer, ns string) ([]workload, error) {
	out, found, err := d.Kube().GetJSON(ctx, "", "namespace", ns)
	if err != nil || !found {
		return nil, err
	}
	var obj struct {
		Metadata struct {
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(out, &obj); err != nil {
		return nil, fmt.Errorf("reading namespace %s: %w", ns, err)
	}
	labels := obj.Metadata.Labels
	if labels[managedByLabel] != "ois" {
		return nil, fmt.Errorf("namespace %q is not managed by ois; refusing to scale it", ns)
	}
	if project := d.Kube().Project; project != "" && labels[partOfLabel] != project {
		return nil, fmt.Errorf("namespace %q belongs to project %q, not %q; refusing to scale it", ns, labels[partOfLabel], project)
	}
	return workloads(ctx, d, ns)
}

// workloads lists the namespace's Deployments and StatefulSets, sorted by kind and name.
func workloads(ctx context.Context, d Deployer, ns string) ([]workload, error) {
	out, found, err := d.Kube().GetJSON(ctx, ns, "deployment,statefulset")
	if err != nil || !found {
		return nil, err
	}
	var list struct {
		Items []workload `json:"items"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("listing workloads in %s: %w", ns, err)
	}
	slices.SortFunc(list.Items, func(a, b workload) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Metadata.Name, b.Metadata.Name))
	})
	return list.Items, nil
}
