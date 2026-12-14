package actions

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
)

func object(apiVersion, kind, ns, name string, annotations map[string]string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": apiVersion, "kind": kind,
		"spec": map[string]any{"replicas": int64(2)}}}
	u.SetNamespace(ns)
	u.SetName(name)
	u.SetAnnotations(annotations)
	return u
}

func cluster(objs ...runtime.Object) *dynfake.FakeDynamicClient {
	return dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Group: "apps", Version: "v1", Resource: "deployments"}: "DeploymentList",
		{Version: "v1", Resource: "pods"}:                       "PodList",
	}, objs...)
}

var deployments = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}

func TestRestart(t *testing.T) {
	dyn := cluster(object("apps/v1", "Deployment", "shop", "web", nil))
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	res, err := Run(context.Background(), dyn, Request{Action: Restart, Group: "apps", Kind: "Deployment", Namespace: "shop", Name: "web"}, now)
	if err != nil || !strings.Contains(res.Message, "restarting") || res.Warning != "" {
		t.Fatalf("restart: %+v %v", res, err)
	}
	got, _ := dyn.Resource(deployments).Namespace("shop").Get(context.Background(), "web", metav1.GetOptions{})
	at, _, _ := unstructured.NestedString(got.Object, "spec", "template", "metadata", "annotations", "kubectl.kubernetes.io/restartedAt")
	if at != "2026-12-13T10:00:00Z" {
		t.Errorf("restartedAt = %q", at)
	}
}

func TestScale(t *testing.T) {
	helm := map[string]string{"meta.helm.sh/release-name": "web", "meta.helm.sh/release-namespace": "shop"}
	dyn := cluster(object("apps/v1", "Deployment", "shop", "web", helm), object("apps/v1", "Deployment", "shop", "tool", nil))
	three := int32(3)
	res, err := Run(context.Background(), dyn, Request{Action: Scale, Group: "apps", Kind: "Deployment", Namespace: "shop", Name: "web", Replicas: &three}, time.Now())
	if err != nil || !strings.Contains(res.Message, "scaled to 3") {
		t.Fatalf("scale: %+v %v", res, err)
	}
	if !strings.Contains(res.Warning, "temporary") || !strings.Contains(res.Warning, "shop/web") {
		t.Errorf("warning = %q", res.Warning)
	}
	var patched bool
	for _, a := range dyn.Actions() {
		if a.GetVerb() == "patch" && a.GetSubresource() == "scale" {
			patched = true
		}
	}
	if !patched {
		t.Errorf("no patch of the scale subresource: %v", dyn.Actions())
	}
	// Not managed by Helm: nothing will undo it.
	res, err = Run(context.Background(), dyn, Request{Action: Scale, Group: "apps", Kind: "Deployment", Namespace: "shop", Name: "tool", Replicas: &three}, time.Now())
	if err != nil || res.Warning != "" {
		t.Errorf("unmanaged: %+v %v", res, err)
	}
}

func TestDeletePod(t *testing.T) {
	dyn := cluster(object("v1", "Pod", "shop", "web-1", nil))
	res, err := Run(context.Background(), dyn, Request{Action: DeletePod, Kind: "Pod", Namespace: "shop", Name: "web-1"}, time.Now())
	if err != nil || !strings.Contains(res.Message, "deleted") {
		t.Fatalf("delete: %+v %v", res, err)
	}
	if _, err := dyn.Resource(schema.GroupVersionResource{Version: "v1", Resource: "pods"}).Namespace("shop").Get(context.Background(), "web-1", metav1.GetOptions{}); err == nil {
		t.Error("pod still there")
	}
}

func TestCheck(t *testing.T) {
	n := int32(2)
	tooMany := int32(MaxReplicas + 1)
	neg := int32(-1)
	bad := []Request{
		{Action: Restart, Group: "apps", Kind: "Deployment", Name: "web"},
		{Action: Restart, Kind: "Pod", Namespace: "a", Name: "p"},
		{Action: Restart, Group: "apps", Kind: "ReplicaSet", Namespace: "a", Name: "r"},
		{Action: Scale, Group: "apps", Kind: "DaemonSet", Namespace: "a", Name: "d", Replicas: &n},
		{Action: Scale, Group: "apps", Kind: "Deployment", Namespace: "a", Name: "d"},
		{Action: Scale, Group: "apps", Kind: "Deployment", Namespace: "a", Name: "d", Replicas: &tooMany},
		{Action: Scale, Group: "apps", Kind: "Deployment", Namespace: "a", Name: "d", Replicas: &neg},
		{Action: DeletePod, Group: "apps", Kind: "Deployment", Namespace: "a", Name: "d"},
		{Action: DeletePod, Kind: "Secret", Namespace: "a", Name: "s"},
		{Action: "drain", Kind: "Pod", Namespace: "a", Name: "p"},
	}
	for _, r := range bad {
		if err := Check(r); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", r, err)
		}
	}
	good := []Request{
		{Action: Restart, Group: "apps", Kind: "StatefulSet", Namespace: "a", Name: "s"},
		{Action: Scale, Group: "apps", Kind: "StatefulSet", Namespace: "a", Name: "s", Replicas: &n},
		{Action: DeletePod, Kind: "Pod", Namespace: "a", Name: "p"},
	}
	for _, r := range good {
		if err := Check(r); err != nil {
			t.Errorf("%+v: %v", r, err)
		}
	}
}
