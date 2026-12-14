package status

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"helm.sh/helm/v4/pkg/action"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/jgermade/k8smatic/internal/apply"
	"github.com/jgermade/k8smatic/internal/stack"
)

func readyNode(name string, labels map[string]string, conds ...corev1.NodeCondition) *corev1.Node {
	n := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
		Status: corev1.NodeStatus{
			NodeInfo:   corev1.NodeSystemInfo{KubeletVersion: "v1.37.3+k3s1"},
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		},
	}
	n.Status.Conditions = append(n.Status.Conditions, conds...)
	return n
}

func deployment(name string, ready int64) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": name, "namespace": "apps", "generation": int64(1)},
		"spec":     map[string]any{"replicas": int64(1)},
		"status": map[string]any{
			"observedGeneration": int64(1), "replicas": int64(1), "updatedReplicas": int64(1),
			"readyReplicas": ready, "availableReplicas": ready,
			"conditions": []any{
				map[string]any{"type": "Available", "status": map[bool]string{true: "True", false: "False"}[ready > 0]},
				map[string]any{"type": "Progressing", "status": "True", "reason": "NewReplicaSetAvailable"},
			},
		},
	}}
}

func configMap(name string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": name, "namespace": "apps"},
	}}
}

func manifest(objs ...string) string {
	return "---\n# Source: x\n" + strings.Join(objs, "\n---\n# Source: y\n")
}

const (
	webDeploy  = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n"
	slowDeploy = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: slow\n"
	webCM      = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: web\n"
	goneCM     = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: gone\n  namespace: apps\n"
)

type fixture struct {
	clients Clients
	mem     *driver.Memory
}

func newFixture(t *testing.T, nodes []runtime.Object, live ...runtime.Object) *fixture {
	t.Helper()
	kube := fake.NewClientset(nodes...)
	kube.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{GitVersion: "v1.37.3+k3s1"}
	mapper := meta.NewDefaultRESTMapper(nil)
	mapper.Add(schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"}, meta.RESTScopeNamespace)
	mapper.Add(schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}, meta.RESTScopeNamespace)
	f := &fixture{mem: driver.NewMemory()}
	f.clients = Clients{
		Kube:    kube,
		Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), live...),
		Mapper:  mapper,
		Server:  "https://203.0.113.7:6443",
		Helm: func(ns string) (*action.Configuration, error) {
			f.mem.SetNamespace(ns)
			cfg := action.NewConfiguration()
			cfg.Releases = storage.Init(f.mem)
			cfg.KubeClient = &kubefake.PrintingKubeClient{Out: io.Discard}
			return cfg, nil
		},
	}
	return f
}

func (f *fixture) release(t *testing.T, ns, name, chartVersion, stackName string, st rcommon.Status, man string) {
	t.Helper()
	f.mem.SetNamespace(ns)
	labels := map[string]string{}
	if stackName != "" {
		labels[apply.StackLabel] = stackName
	}
	rel := &release.Release{
		Name: name, Namespace: ns, Version: 1, Manifest: man, Labels: labels,
		Chart: &chart.Chart{Metadata: &chart.Metadata{Name: name, Version: chartVersion}},
		Info:  &release.Info{Status: st, Description: "boom"},
	}
	if err := storage.Init(f.mem).Create(rel); err != nil {
		t.Fatal(err)
	}
}

func find(t *testing.T, r Report, id string) Release {
	t.Helper()
	for _, rel := range r.Releases {
		if rel.ID == id {
			return rel
		}
	}
	t.Fatalf("no release %s in %+v", id, r.Releases)
	return Release{}
}

func TestHealthyCluster(t *testing.T) {
	f := newFixture(t,
		[]runtime.Object{readyNode("vps", map[string]string{"node-role.kubernetes.io/control-plane": "true", "node-role.kubernetes.io/master": "true"})},
		deployment("web", 1), configMap("web"))
	f.release(t, "apps", "web", "1.0.0", "home", rcommon.StatusDeployed, manifest(webDeploy, webCM))

	r, err := Get(context.Background(), f.clients, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Version != "v1.37.3+k3s1" || len(r.Nodes) != 1 || !r.Nodes[0].Ready ||
		strings.Join(r.Nodes[0].Roles, ",") != "control-plane,master" {
		t.Errorf("report = %+v", r)
	}
	web := find(t, r, "apps/web")
	if web.Health != Healthy || web.Stack != "home" || web.Chart != "web" || web.Version != "1.0.0" || len(web.Problems) != 0 {
		t.Errorf("web = %+v", web)
	}
	if !r.OK() {
		t.Error("report must be OK")
	}

	var out bytes.Buffer
	if err := WriteText(&out, "home", r); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Cluster home  https://203.0.113.7:6443  Kubernetes v1.37.3+k3s1", "vps", "Ready", "apps/web", "web-1.0.0", "healthy", "All healthy."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("text output missing %q:\n%s", want, out.String())
		}
	}
}

func TestUnhealthyObjects(t *testing.T) {
	f := newFixture(t, []runtime.Object{readyNode("vps", nil)}, deployment("slow", 0))
	f.release(t, "apps", "slow", "1.0.0", "home", rcommon.StatusDeployed, manifest(slowDeploy, goneCM))
	f.release(t, "apps", "broken", "1.0.0", "home", rcommon.StatusFailed, "")
	f.release(t, "apps", "busy", "1.0.0", "home", rcommon.StatusPendingUpgrade, "")

	r, err := Get(context.Background(), f.clients, nil)
	if err != nil {
		t.Fatal(err)
	}
	slow := find(t, r, "apps/slow")
	// A missing object ranks worse than one still progressing.
	if slow.Health != Missing || len(slow.Problems) != 2 {
		t.Errorf("slow = %+v", slow)
	}
	joined := strings.Join(slow.Problems, "\n")
	if !strings.Contains(joined, "Deployment apps/slow:") || !strings.Contains(joined, "ConfigMap apps/gone: not found") {
		t.Errorf("problems = %s", joined)
	}
	if b := find(t, r, "apps/broken"); b.Health != Unhealthy || !strings.Contains(b.Problems[0], "boom") {
		t.Errorf("broken = %+v", b)
	}
	if b := find(t, r, "apps/busy"); b.Health != Progressing {
		t.Errorf("busy = %+v", b)
	}
	if r.OK() {
		t.Error("report must not be OK")
	}
	var out bytes.Buffer
	WriteText(&out, "home", r)
	if !strings.Contains(out.String(), "Problems:\n") || !strings.Contains(out.String(), "  - apps/slow: ConfigMap apps/gone: not found in the cluster") {
		t.Errorf("text output:\n%s", out.String())
	}
}

func TestNodeProblems(t *testing.T) {
	notReady := readyNode("a", nil)
	notReady.Status.Conditions[0] = corev1.NodeCondition{Type: corev1.NodeReady, Status: corev1.ConditionFalse, Message: "kubelet stopped posting status"}
	pressure := readyNode("b", nil, corev1.NodeCondition{Type: corev1.NodeDiskPressure, Status: corev1.ConditionTrue})
	cordoned := readyNode("c", nil)
	cordoned.Spec.Unschedulable = true
	f := newFixture(t, []runtime.Object{notReady, pressure, cordoned})

	r, err := Get(context.Background(), f.clients, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Nodes[0].Ready || !strings.Contains(r.Nodes[0].Problems[0], "kubelet stopped") {
		t.Errorf("a = %+v", r.Nodes[0])
	}
	if !r.Nodes[1].Ready || r.Nodes[1].Problems[0] != "DiskPressure" {
		t.Errorf("b = %+v", r.Nodes[1])
	}
	if r.Nodes[2].Problems[0] != "cordoned (unschedulable)" {
		t.Errorf("c = %+v", r.Nodes[2])
	}
	if r.OK() {
		t.Error("report must not be OK")
	}

	empty := newFixture(t, nil)
	r, _ = Get(context.Background(), empty.clients, nil)
	if r.OK() {
		t.Error("a cluster without nodes is not OK")
	}
}

func TestCompareWithStack(t *testing.T) {
	f := newFixture(t, []runtime.Object{readyNode("vps", nil)}, configMap("web"))
	f.release(t, "apps", "web", "1.0.0", "home", rcommon.StatusDeployed, manifest(webCM))
	f.release(t, "apps", "old", "1.0.0", "home", rcommon.StatusDeployed, "")
	f.release(t, "apps", "manual", "2.0.0", "", rcommon.StatusDeployed, "")
	f.release(t, "apps", "other", "1.0.0", "lab", rcommon.StatusDeployed, "")

	s, err := stack.Parse([]byte("apiVersion: k8smatic/v1\nkind: Stack\nmetadata: {name: home}\nreleases:\n" +
		"  - {name: web, namespace: apps, chart: ./web, version: v1.1.0}\n" +
		"  - {name: manual, namespace: apps, chart: ./manual, version: 2.0.0}\n" +
		"  - {name: db, namespace: data, chart: ./db, version: 0.1.0}\n"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := Get(context.Background(), f.clients, s)
	if err != nil {
		t.Fatal(err)
	}
	check := func(id, want string) {
		t.Helper()
		rel := find(t, r, id)
		if want == "" {
			if len(rel.Problems) != 0 {
				t.Errorf("%s problems = %v", id, rel.Problems)
			}
			return
		}
		if !strings.Contains(strings.Join(rel.Problems, "; "), want) {
			t.Errorf("%s problems = %v, want %q", id, rel.Problems, want)
		}
	}
	check("apps/web", "chart version 1.0.0, the stack wants v1.1.0")
	check("apps/old", "orphaned")
	check("apps/manual", "adopt: true")
	check("apps/other", "") // another stack's release is not this stack's business
	check("data/db", "not installed")
	if find(t, r, "data/db").Health != Missing {
		t.Error("an undeployed release must be missing")
	}
	// Sorted by ID.
	var ids []string
	for _, rel := range r.Releases {
		ids = append(ids, rel.ID)
	}
	if strings.Join(ids, " ") != "apps/manual apps/old apps/other apps/web data/db" {
		t.Errorf("order = %v", ids)
	}
}

func TestJSON(t *testing.T) {
	f := newFixture(t, []runtime.Object{readyNode("vps", nil)})
	r, _ := Get(context.Background(), f.clients, nil)
	var out bytes.Buffer
	if err := WriteJSON(&out, "home", r); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Cluster string
		OK      bool
		Nodes   []Node
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Cluster != "home" || !got.OK || len(got.Nodes) != 1 {
		t.Errorf("json = %s (%v)", out.String(), err)
	}
}
