// Package graph builds the resource graph the web UI draws: one node per
// object, edges for ownership (ownerReferences), traffic (Service selectors,
// Ingress, Gateway API and Traefik routes) and storage (Pod volumes), and the
// Helm release each object belongs to.
//
// Build is a pure function of the objects, so it is tested without a cluster;
// Watcher feeds it from informers.
package graph

import (
	"cmp"
	"slices"
	"strings"

	"github.com/fluxcd/cli-utils/pkg/kstatus/status"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
)

// Health of a node, the same words the status report uses.
const (
	Healthy     = "healthy"
	Progressing = "progressing"
	Unhealthy   = "unhealthy"
	Unknown     = "unknown"
)

// Edge kinds.
const (
	Owns   = "owns"   // ownerReferences: the owner made the object
	Routes = "routes" // traffic: route -> Service -> Pod
	Mounts = "mounts" // a Pod uses a PersistentVolumeClaim
)

// Node is one object.
type Node struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Group     string `json:"group,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	// Release is the Helm release as "namespace/name", inherited from the
	// owner when the object itself carries no Helm annotation (Pods).
	Release string `json:"release,omitempty"`
	Health  string `json:"health"`
	Message string `json:"message,omitempty"`
	// Owner is the ID of the controlling owner, if it is in the graph. The UI
	// uses it to fold replicas of the same owner into one node.
	Owner string `json:"owner,omitempty"`
}

// Edge joins two nodes by ID.
type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
}

// Graph is a snapshot of the cluster.
type Graph struct {
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`
	// Missing lists the kinds that could not be read (no permission, or the
	// API server does not serve them), so the UI can say what it cannot show.
	Missing []string `json:"missing,omitempty"`
}

// ID is the node ID of an object: group/Kind/namespace/name, with "core" for
// the core group.
func ID(group, kind, namespace, name string) string {
	if group == "" {
		group = "core"
	}
	return group + "/" + kind + "/" + namespace + "/" + name
}

func objID(o *unstructured.Unstructured) string {
	gvk := o.GroupVersionKind()
	return ID(gvk.Group, gvk.Kind, o.GetNamespace(), o.GetName())
}

// Build turns objects into a graph. Objects of kinds it does not know become
// plain nodes with ownership edges.
func Build(objs []*unstructured.Unstructured) Graph {
	g := Graph{Nodes: []Node{}, Edges: []Edge{}}
	byUID := map[types.UID]string{}
	byID := map[string]*unstructured.Unstructured{}
	var kept []*unstructured.Unstructured
	for _, o := range objs {
		if hidden(o) {
			continue
		}
		id := objID(o)
		if _, dup := byID[id]; dup {
			continue
		}
		byID[id] = o
		byUID[o.GetUID()] = id
		kept = append(kept, o)
	}

	edges := map[Edge]bool{}
	add := func(from, to, kind string) {
		if from == to || byID[from] == nil || byID[to] == nil {
			return
		}
		edges[Edge{From: from, To: to, Kind: kind}] = true
	}

	owner := map[string]string{}
	for _, o := range kept {
		id := objID(o)
		for _, ref := range o.GetOwnerReferences() {
			oid, ok := byUID[ref.UID]
			if !ok {
				continue
			}
			add(oid, id, Owns)
			if ref.Controller != nil && *ref.Controller {
				owner[id] = oid
			}
		}
	}

	// Pods by namespace, for selectors.
	pods := map[string][]*unstructured.Unstructured{}
	for _, o := range kept {
		if isCore(o, "Pod") {
			pods[o.GetNamespace()] = append(pods[o.GetNamespace()], o)
		}
	}
	for _, o := range kept {
		id, ns := objID(o), o.GetNamespace()
		gvk := o.GroupVersionKind()
		switch {
		case isCore(o, "Service"):
			sel, found, _ := unstructured.NestedStringMap(o.Object, "spec", "selector")
			if !found || len(sel) == 0 {
				continue
			}
			s := labels.SelectorFromSet(sel)
			for _, p := range pods[ns] {
				if s.Matches(labels.Set(p.GetLabels())) {
					add(id, objID(p), Routes)
				}
			}
		case isCore(o, "Pod"):
			vols, _, _ := unstructured.NestedSlice(o.Object, "spec", "volumes")
			for _, v := range vols {
				if claim, ok := str(v, "persistentVolumeClaim", "claimName"); ok {
					add(id, ID("", "PersistentVolumeClaim", ns, claim), Mounts)
				}
			}
		case gvk.Group == "networking.k8s.io" && gvk.Kind == "Ingress":
			for _, svc := range ingressServices(o) {
				add(id, ID("", "Service", ns, svc), Routes)
			}
		case gvk.Group == "gateway.networking.k8s.io" && strings.HasSuffix(gvk.Kind, "Route"):
			for _, ref := range refs(o, []string{"spec", "rules"}, "backendRefs") {
				if ref.kind == "Service" && (ref.group == "" || ref.group == "core") {
					add(id, ID("", "Service", cmp.Or(ref.namespace, ns), ref.name), Routes)
				}
			}
			for _, ref := range refsAt(o, "spec", "parentRefs") {
				if ref.kind == "" || ref.kind == "Gateway" {
					add(ID("gateway.networking.k8s.io", "Gateway", cmp.Or(ref.namespace, ns), ref.name), id, Routes)
				}
			}
		case gvk.Group == "traefik.io" && gvk.Kind == "IngressRoute":
			for _, ref := range refs(o, []string{"spec", "routes"}, "services") {
				if ref.kind == "" || ref.kind == "Service" {
					add(id, ID("", "Service", cmp.Or(ref.namespace, ns), ref.name), Routes)
				}
			}
		}
	}

	for _, o := range kept {
		h, msg := health(o)
		g.Nodes = append(g.Nodes, Node{
			ID:        objID(o),
			Kind:      o.GetKind(),
			Group:     o.GroupVersionKind().Group,
			Namespace: o.GetNamespace(),
			Name:      o.GetName(),
			Release:   release(o, owner, byID),
			Health:    h,
			Message:   msg,
			Owner:     owner[objID(o)],
		})
	}
	slices.SortFunc(g.Nodes, func(a, b Node) int { return strings.Compare(a.ID, b.ID) })
	for e := range edges {
		g.Edges = append(g.Edges, e)
	}
	slices.SortFunc(g.Edges, func(a, b Edge) int {
		return cmp.Or(strings.Compare(a.From, b.From), strings.Compare(a.To, b.To), strings.Compare(a.Kind, b.Kind))
	})
	return g
}

func isCore(o *unstructured.Unstructured, kind string) bool {
	gvk := o.GroupVersionKind()
	return gvk.Group == "" && gvk.Kind == kind
}

// hidden drops noise: ReplicaSets a Deployment has scaled to zero (old
// revisions kept for rollback).
func hidden(o *unstructured.Unstructured) bool {
	gvk := o.GroupVersionKind()
	if gvk.Group == "apps" && gvk.Kind == "ReplicaSet" && len(o.GetOwnerReferences()) > 0 {
		want, _, _ := unstructured.NestedInt64(o.Object, "spec", "replicas")
		have, _, _ := unstructured.NestedInt64(o.Object, "status", "replicas")
		return want == 0 && have == 0
	}
	return false
}

// release is the object's Helm release, or the one of its controlling owner.
func release(o *unstructured.Unstructured, owner map[string]string, byID map[string]*unstructured.Unstructured) string {
	for seen := 0; o != nil && seen < 8; seen++ {
		a := o.GetAnnotations()
		if name := a["meta.helm.sh/release-name"]; name != "" {
			return cmp.Or(a["meta.helm.sh/release-namespace"], o.GetNamespace()) + "/" + name
		}
		o = byID[owner[objID(o)]]
	}
	return ""
}

func health(o *unstructured.Unstructured) (string, string) {
	res, err := status.Compute(o)
	if err != nil {
		return Unknown, err.Error()
	}
	switch res.Status {
	case status.CurrentStatus:
		return Healthy, ""
	case status.InProgressStatus, status.TerminatingStatus:
		return Progressing, res.Message
	case status.FailedStatus:
		return Unhealthy, res.Message
	default:
		return Unknown, res.Message
	}
}

func str(v any, path ...string) (string, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return "", false
	}
	s, found, _ := unstructured.NestedString(m, path...)
	return s, found && s != ""
}

func ingressServices(o *unstructured.Unstructured) []string {
	var out []string
	if s, ok := str(o.Object, "spec", "defaultBackend", "service", "name"); ok {
		out = append(out, s)
	}
	rules, _, _ := unstructured.NestedSlice(o.Object, "spec", "rules")
	for _, r := range rules {
		m, _ := r.(map[string]any)
		paths, _, _ := unstructured.NestedSlice(m, "http", "paths")
		for _, p := range paths {
			if s, ok := str(p, "backend", "service", "name"); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

type ref struct{ group, kind, namespace, name string }

func toRef(v any) (ref, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return ref{}, false
	}
	get := func(k string) string { s, _ := m[k].(string); return s }
	r := ref{group: get("group"), kind: get("kind"), namespace: get("namespace"), name: get("name")}
	return r, r.name != ""
}

// refsAt reads a list of references at path.
func refsAt(o *unstructured.Unstructured, path ...string) []ref {
	list, _, _ := unstructured.NestedSlice(o.Object, path...)
	var out []ref
	for _, v := range list {
		if r, ok := toRef(v); ok {
			out = append(out, r)
		}
	}
	return out
}

// refs reads the references in field of every item of the list at path.
// Gateway API backendRefs default to kind Service.
func refs(o *unstructured.Unstructured, path []string, field string) []ref {
	items, _, _ := unstructured.NestedSlice(o.Object, path...)
	var out []ref
	for _, it := range items {
		m, _ := it.(map[string]any)
		list, _ := m[field].([]any)
		for _, v := range list {
			if r, ok := toRef(v); ok {
				if r.kind == "" && field == "backendRefs" {
					r.kind = "Service"
				}
				out = append(out, r)
			}
		}
	}
	return out
}
