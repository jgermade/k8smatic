package graph

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

// objects parses YAML documents separated by "---".
func objects(t *testing.T, docs string) []*unstructured.Unstructured {
	t.Helper()
	var out []*unstructured.Unstructured
	for _, d := range strings.Split(docs, "\n---\n") {
		// Through JSON, so numbers are int64 as the API machinery decodes them.
		j, err := yaml.YAMLToJSON([]byte(d))
		if err != nil {
			t.Fatal(err)
		}
		u := &unstructured.Unstructured{}
		if err := u.UnmarshalJSON(j); err != nil {
			t.Fatal(err)
		}
		out = append(out, u)
	}
	return out
}

const shop = `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: shop
  uid: d1
  generation: 1
  annotations: {meta.helm.sh/release-name: web, meta.helm.sh/release-namespace: shop}
spec: {replicas: 2}
status: {observedGeneration: 1, replicas: 2, updatedReplicas: 2, readyReplicas: 2, availableReplicas: 2, conditions: [{type: Available, status: "True"}, {type: Progressing, status: "True", reason: NewReplicaSetAvailable}]}
---
apiVersion: apps/v1
kind: ReplicaSet
metadata:
  name: web-new
  namespace: shop
  uid: r1
  generation: 1
  ownerReferences: [{apiVersion: apps/v1, kind: Deployment, name: web, uid: d1, controller: true}]
spec: {replicas: 2}
status: {observedGeneration: 1, replicas: 2, readyReplicas: 2, availableReplicas: 2, fullyLabeledReplicas: 2}
---
apiVersion: apps/v1
kind: ReplicaSet
metadata:
  name: web-old
  namespace: shop
  uid: r0
  ownerReferences: [{apiVersion: apps/v1, kind: Deployment, name: web, uid: d1, controller: true}]
spec: {replicas: 0}
status: {replicas: 0}
---
apiVersion: v1
kind: Pod
metadata:
  name: web-a
  namespace: shop
  uid: p1
  labels: {app: web}
  ownerReferences: [{apiVersion: apps/v1, kind: ReplicaSet, name: web-new, uid: r1, controller: true}]
spec:
  volumes: [{name: data, persistentVolumeClaim: {claimName: data}}]
status:
  phase: Running
  conditions: [{type: Ready, status: "True"}]
---
apiVersion: v1
kind: Pod
metadata:
  name: web-b
  namespace: shop
  uid: p2
  labels: {app: web}
  ownerReferences: [{apiVersion: apps/v1, kind: ReplicaSet, name: web-new, uid: r1, controller: true}]
status:
  phase: Pending
  conditions: [{type: PodScheduled, status: "False", reason: Unschedulable}]
---
apiVersion: v1
kind: Pod
metadata: {name: other, namespace: shop, uid: p3, labels: {app: other}}
status: {phase: Running, conditions: [{type: Ready, status: "True"}]}
---
apiVersion: v1
kind: Pod
metadata: {name: web-elsewhere, namespace: other, uid: p4, labels: {app: web}}
status: {phase: Running}
---
apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop, uid: s1}
spec: {selector: {app: web}}
---
apiVersion: v1
kind: Service
metadata: {name: external, namespace: shop, uid: s2}
spec: {type: ExternalName, externalName: example.com}
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: data, namespace: shop, uid: c1}
status: {phase: Bound}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, namespace: shop, uid: i1}
spec:
  rules: [{host: shop.example.com, http: {paths: [{path: /, pathType: Prefix, backend: {service: {name: web, port: {number: 80}}}}]}}]
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata: {name: public, namespace: infra, uid: g1}
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: web, namespace: shop, uid: h1}
spec:
  parentRefs: [{name: public, namespace: infra}]
  rules: [{backendRefs: [{name: web, port: 80}]}]
---
apiVersion: traefik.io/v1alpha1
kind: IngressRoute
metadata: {name: web, namespace: shop, uid: t1}
spec:
  routes: [{match: Host(shop.example.com), kind: Rule, services: [{name: web, port: 80}]}]
`

func TestBuild(t *testing.T) {
	g := Build(objects(t, shop))

	nodes := map[string]Node{}
	for _, n := range g.Nodes {
		nodes[n.ID] = n
	}
	if _, ok := nodes["apps/ReplicaSet/shop/web-old"]; ok {
		t.Error("a ReplicaSet scaled to zero by its Deployment should be hidden")
	}
	if len(g.Nodes) != 13 {
		t.Errorf("got %d nodes, want 13", len(g.Nodes))
	}

	edges := map[Edge]bool{}
	for _, e := range g.Edges {
		edges[e] = true
	}
	want := []Edge{
		{"apps/Deployment/shop/web", "apps/ReplicaSet/shop/web-new", Owns},
		{"apps/ReplicaSet/shop/web-new", "core/Pod/shop/web-a", Owns},
		{"apps/ReplicaSet/shop/web-new", "core/Pod/shop/web-b", Owns},
		{"core/Service/shop/web", "core/Pod/shop/web-a", Routes},
		{"core/Service/shop/web", "core/Pod/shop/web-b", Routes},
		{"core/Pod/shop/web-a", "core/PersistentVolumeClaim/shop/data", Mounts},
		{"networking.k8s.io/Ingress/shop/web", "core/Service/shop/web", Routes},
		{"gateway.networking.k8s.io/HTTPRoute/shop/web", "core/Service/shop/web", Routes},
		{"gateway.networking.k8s.io/Gateway/infra/public", "gateway.networking.k8s.io/HTTPRoute/shop/web", Routes},
		{"traefik.io/IngressRoute/shop/web", "core/Service/shop/web", Routes},
	}
	for _, e := range want {
		if !edges[e] {
			t.Errorf("missing edge %+v", e)
		}
	}
	if len(g.Edges) != len(want) {
		t.Errorf("got %d edges, want %d: %+v", len(g.Edges), len(want), g.Edges)
	}

	// The Helm release follows the owner chain down to the Pods.
	for _, id := range []string{"apps/Deployment/shop/web", "apps/ReplicaSet/shop/web-new", "core/Pod/shop/web-a"} {
		if got := nodes[id].Release; got != "shop/web" {
			t.Errorf("%s release = %q, want shop/web", id, got)
		}
	}
	if got := nodes["core/Pod/shop/other"].Release; got != "" {
		t.Errorf("unowned pod release = %q", got)
	}
	if got := nodes["core/Pod/shop/web-a"].Owner; got != "apps/ReplicaSet/shop/web-new" {
		t.Errorf("pod owner = %q", got)
	}

	if h := nodes["core/Pod/shop/web-a"].Health; h != Healthy {
		t.Errorf("running ready pod health = %q", h)
	}
	if h := nodes["core/Pod/shop/web-b"].Health; h == Healthy {
		t.Errorf("unschedulable pod health = %q", h)
	}
	if h := nodes["apps/Deployment/shop/web"].Health; h != Healthy {
		t.Errorf("deployment health = %q (%s)", h, nodes["apps/Deployment/shop/web"].Message)
	}
}

func TestBuildIsDeterministic(t *testing.T) {
	a := Build(objects(t, shop))
	objs := objects(t, shop)
	for i, j := 0, len(objs)-1; i < j; i, j = i+1, j-1 {
		objs[i], objs[j] = objs[j], objs[i]
	}
	b := Build(objs)
	if len(a.Nodes) != len(b.Nodes) || len(a.Edges) != len(b.Edges) {
		t.Fatal("different sizes")
	}
	for i := range a.Nodes {
		if a.Nodes[i] != b.Nodes[i] {
			t.Errorf("node %d: %+v vs %+v", i, a.Nodes[i], b.Nodes[i])
		}
	}
	for i := range a.Edges {
		if a.Edges[i] != b.Edges[i] {
			t.Errorf("edge %d differs", i)
		}
	}
}

func TestBuildIgnoresEdgesToMissingObjects(t *testing.T) {
	g := Build(objects(t, `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, namespace: shop, uid: i1}
spec: {defaultBackend: {service: {name: gone, port: {number: 80}}}}`))
	if len(g.Edges) != 0 {
		t.Errorf("edges to objects not in the graph: %+v", g.Edges)
	}
}
