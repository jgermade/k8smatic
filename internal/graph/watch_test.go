package graph

import (
	"context"
	"errors"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
)

func init() {
	Quiet, MaxWait = 10*time.Millisecond, 100*time.Millisecond
}

func fakeClient(t *testing.T, objs ...runtime.Object) *dynfake.FakeDynamicClient {
	t.Helper()
	kinds := map[schema.GroupVersionResource]string{}
	for _, gvr := range Resources {
		kinds[gvr] = kindOf(gvr) + "List"
	}
	return dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), kinds, objs...)
}

func kindOf(gvr schema.GroupVersionResource) string {
	return map[string]string{
		"pods": "Pod", "services": "Service", "persistentvolumeclaims": "PersistentVolumeClaim",
		"deployments": "Deployment", "replicasets": "ReplicaSet", "statefulsets": "StatefulSet",
		"daemonsets": "DaemonSet", "jobs": "Job", "cronjobs": "CronJob", "ingresses": "Ingress",
		"gateways": "Gateway", "httproutes": "HTTPRoute", "ingressroutes": "IngressRoute",
	}[gvr.Resource]
}

func pod(ns, name string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion("v1")
	u.SetKind("Pod")
	u.SetNamespace(ns)
	u.SetName(name)
	u.SetManagedFields([]metav1.ManagedFieldsEntry{{Manager: "test"}})
	return u
}

func next(t *testing.T, ch <-chan Update) Update {
	t.Helper()
	select {
	case u, ok := <-ch:
		if !ok {
			t.Fatal("subscription closed")
		}
		return u
	case <-time.After(5 * time.Second):
		t.Fatal("no update")
	}
	return Update{}
}

// waitFor reads updates until one has n nodes.
func waitFor(t *testing.T, ch <-chan Update, n int) *Graph {
	t.Helper()
	for {
		u := next(t, ch)
		if u.Err != nil {
			t.Fatal(u.Err)
		}
		if len(u.Graph.Nodes) == n {
			return u.Graph
		}
	}
}

func TestWatchFollowsChangesAndSkipsForbiddenKinds(t *testing.T) {
	dyn := fakeClient(t, pod("shop", "a"))
	dyn.PrependReactor("list", "ingressroutes", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("forbidden")
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan Graph, 16)
	done := make(chan error, 1)
	go func() { done <- Watch(ctx, dyn, func(g Graph) { got <- g }) }()

	first := <-got
	if len(first.Nodes) != 1 || first.Nodes[0].Name != "a" {
		t.Fatalf("first snapshot: %+v", first.Nodes)
	}
	if len(first.Missing) != 1 || first.Missing[0] != "ingressroutes.traefik.io" {
		t.Errorf("missing = %v", first.Missing)
	}

	podsRes := Resources[0]
	if _, err := dyn.Resource(podsRes).Namespace("shop").Create(ctx, pod("shop", "b"), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for g := range got {
		if len(g.Nodes) == 2 {
			break
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Watch returned %v after cancel", err)
	}
}

func TestWatchFailsWhenNothingIsReadable(t *testing.T) {
	dyn := fakeClient(t)
	dyn.PrependReactor("list", "*", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("forbidden")
	})
	if err := Watch(context.Background(), dyn, func(Graph) {}); err == nil {
		t.Fatal("want an error")
	}
}

func TestSlimDropsManagedFields(t *testing.T) {
	p := pod("shop", "a")
	p.SetAnnotations(map[string]string{"kubectl.kubernetes.io/last-applied-configuration": "{}", "keep": "1"})
	out, _ := slim(p)
	u := out.(*unstructured.Unstructured)
	if u.GetManagedFields() != nil || len(u.GetAnnotations()) != 1 {
		t.Errorf("slim kept %v %v", u.GetManagedFields(), u.GetAnnotations())
	}
}

func TestHubSharesOneWatchPerIdentity(t *testing.T) {
	dyn := fakeClient(t, pod("shop", "a"))
	connects := 0
	h := &Hub{Grace: 20 * time.Millisecond, Connect: func(rest.ImpersonationConfig) (dynamic.Interface, error) {
		connects++
		return dyn, nil
	}}
	owner := rest.ImpersonationConfig{UserName: "k8smatic:o@example.com", Groups: []string{"k8smatic:owners"}}

	ctx1, cancel1 := context.WithCancel(context.Background())
	ch1, err := h.Subscribe(ctx1, owner)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, ch1, 1)

	// A second tab gets the current graph at once, from the same watch.
	ctx2, cancel2 := context.WithCancel(context.Background())
	ch2, _ := h.Subscribe(ctx2, owner)
	waitFor(t, ch2, 1)
	if connects != 1 || h.Watching() != 1 {
		t.Errorf("connects=%d watching=%d, want 1 and 1", connects, h.Watching())
	}

	// Both see changes.
	if _, err := dyn.Resource(Resources[0]).Namespace("shop").Create(context.Background(), pod("shop", "b"), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, ch1, 2)
	waitFor(t, ch2, 2)

	// The watch outlives one tab, and stops Grace after the last one.
	cancel1()
	time.Sleep(50 * time.Millisecond)
	if h.Watching() != 1 {
		t.Error("watch stopped while a subscriber remained")
	}
	cancel2()
	deadline := time.Now().Add(2 * time.Second)
	for h.Watching() != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if h.Watching() != 0 {
		t.Error("watch still running after the last subscriber left")
	}
	if _, ok := <-ch2; ok {
		// drain a pending update, then it must be closed
		if _, ok := <-ch2; ok {
			t.Error("subscription not closed")
		}
	}
}

func TestHubReportsAFailedWatch(t *testing.T) {
	dyn := fakeClient(t)
	dyn.PrependReactor("list", "*", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("forbidden")
	})
	h := &Hub{Grace: time.Second, Connect: func(rest.ImpersonationConfig) (dynamic.Interface, error) { return dyn, nil }}
	ch, err := h.Subscribe(context.Background(), rest.ImpersonationConfig{UserName: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if u := next(t, ch); u.Err == nil {
		t.Fatalf("want an error update, got %+v", u)
	}
	if _, ok := <-ch; ok {
		t.Error("subscription not closed after the error")
	}
	if h.Watching() != 0 {
		t.Error("a failed watch stays registered")
	}
}
