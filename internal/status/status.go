// Package status reports the health of a cluster: its nodes, and its Helm
// releases with the health of the objects each release created.
//
// Object health uses kstatus, which gives a generic verdict (current,
// in progress, failed) for any kind, built-in or custom.
package status

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/fluxcd/cli-utils/pkg/kstatus/status"
	"helm.sh/helm/v4/pkg/action"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	releaseutil "helm.sh/helm/v4/pkg/release/v1/util"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/yaml"

	"github.com/jgermade/k8smatic/internal/apply"
	"github.com/jgermade/k8smatic/internal/stack"
)

// Clients are the cluster connections status needs.
type Clients struct {
	Kube    kubernetes.Interface
	Dynamic dynamic.Interface
	Mapper  meta.RESTMapper
	// Helm returns an action configuration for a namespace ("" = all).
	Helm func(namespace string) (*action.Configuration, error)
	// Server is the API server URL, for display.
	Server string
}

// Health summarizes a release or an object.
type Health string

const (
	Healthy     Health = "healthy"
	Progressing Health = "progressing"
	Unhealthy   Health = "unhealthy"
	Missing     Health = "missing"
	Unknown     Health = "unknown"
)

// Report is the status of a cluster.
type Report struct {
	Server   string    `json:"server"`
	Version  string    `json:"version"`
	Nodes    []Node    `json:"nodes"`
	Releases []Release `json:"releases"`
}

// Node is one node and its problems.
type Node struct {
	Name     string   `json:"name"`
	Ready    bool     `json:"ready"`
	Roles    []string `json:"roles"`
	Version  string   `json:"version"`
	Problems []string `json:"problems,omitempty"`
}

// Release is one Helm release, or a release the stack declares that is not
// installed.
type Release struct {
	ID         string   `json:"id"`
	Revision   int      `json:"revision,omitempty"`
	Chart      string   `json:"chart,omitempty"`
	Version    string   `json:"version,omitempty"`
	HelmStatus string   `json:"helmStatus,omitempty"`
	Stack      string   `json:"stack,omitempty"`
	Health     Health   `json:"health"`
	Problems   []string `json:"problems,omitempty"`
}

// OK reports whether every node is ready and every release healthy.
func (r Report) OK() bool {
	for _, n := range r.Nodes {
		if !n.Ready || len(n.Problems) > 0 {
			return false
		}
	}
	for _, rel := range r.Releases {
		if rel.Health != Healthy || len(rel.Problems) > 0 {
			return false
		}
	}
	return len(r.Nodes) > 0
}

// Get builds the report. With a stack, releases are compared with it:
// declared but missing releases, other versions and other owners are
// reported as problems.
func Get(ctx context.Context, c Clients, s *stack.Stack) (Report, error) {
	r := Report{Server: c.Server}
	v, err := c.Kube.Discovery().ServerVersion()
	if err != nil {
		return r, fmt.Errorf("API server unreachable: %w", err)
	}
	r.Version = v.GitVersion

	nodes, err := c.Kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return r, fmt.Errorf("listing nodes: %w", err)
	}
	for _, n := range nodes.Items {
		r.Nodes = append(r.Nodes, node(n))
	}
	sort.Slice(r.Nodes, func(i, j int) bool { return r.Nodes[i].Name < r.Nodes[j].Name })

	rels, err := releases(c)
	if err != nil {
		return r, err
	}
	installed := map[string]bool{}
	for _, rel := range rels {
		id := rel.Namespace + "/" + rel.Name
		installed[id] = true
		out := Release{
			ID:         id,
			Revision:   rel.Version,
			HelmStatus: string(rel.Info.Status),
			Stack:      rel.Labels[apply.StackLabel],
		}
		if rel.Chart != nil && rel.Chart.Metadata != nil {
			out.Chart, out.Version = rel.Chart.Metadata.Name, rel.Chart.Metadata.Version
		}
		out.Health, out.Problems = releaseHealth(ctx, c, rel)
		r.Releases = append(r.Releases, out)
	}

	if s != nil {
		declared := map[string]stack.Release{}
		for _, d := range s.Releases {
			declared[d.ID()] = d
		}
		for i, rel := range r.Releases {
			d, ok := declared[rel.ID]
			switch {
			case !ok && rel.Stack == s.Metadata.Name:
				r.Releases[i].Problems = append(r.Releases[i].Problems, "orphaned: no longer in the stack file")
			case !ok:
				continue
			case rel.Stack != s.Metadata.Name:
				r.Releases[i].Problems = append(r.Releases[i].Problems, "not managed by this stack (needs adopt: true)")
			case rel.Version != "" && strings.TrimPrefix(rel.Version, "v") != strings.TrimPrefix(d.Version, "v"):
				r.Releases[i].Problems = append(r.Releases[i].Problems,
					fmt.Sprintf("chart version %s, the stack wants %s", rel.Version, d.Version))
			}
		}
		for _, d := range s.Releases {
			if !installed[d.ID()] {
				r.Releases = append(r.Releases, Release{
					ID: d.ID(), Health: Missing, Version: d.Version,
					Problems: []string{"declared in the stack but not installed: run k8smatic apply"},
				})
			}
		}
	}
	sort.SliceStable(r.Releases, func(i, j int) bool { return r.Releases[i].ID < r.Releases[j].ID })
	return r, nil
}

func node(n corev1.Node) Node {
	out := Node{Name: n.Name, Version: n.Status.NodeInfo.KubeletVersion}
	for label := range n.Labels {
		if role, ok := strings.CutPrefix(label, "node-role.kubernetes.io/"); ok && role != "" {
			out.Roles = append(out.Roles, role)
		}
	}
	sort.Strings(out.Roles)
	for _, c := range n.Status.Conditions {
		switch c.Type {
		case corev1.NodeReady:
			out.Ready = c.Status == corev1.ConditionTrue
			if !out.Ready && c.Message != "" {
				out.Problems = append(out.Problems, "not ready: "+c.Message)
			}
		case corev1.NodeMemoryPressure, corev1.NodeDiskPressure, corev1.NodePIDPressure, corev1.NodeNetworkUnavailable:
			if c.Status == corev1.ConditionTrue {
				out.Problems = append(out.Problems, string(c.Type))
			}
		}
	}
	if n.Spec.Unschedulable {
		out.Problems = append(out.Problems, "cordoned (unschedulable)")
	}
	return out
}

// releases lists the latest revision of every release that is not
// uninstalled, in all namespaces.
func releases(c Clients) ([]*release.Release, error) {
	cfg, err := c.Helm("")
	if err != nil {
		return nil, err
	}
	list := action.NewList(cfg)
	list.AllNamespaces = true
	list.StateMask = action.ListDeployed | action.ListFailed | action.ListPendingInstall |
		action.ListPendingUpgrade | action.ListPendingRollback | action.ListUninstalling
	found, err := list.Run()
	if err != nil {
		return nil, fmt.Errorf("listing releases: %w", err)
	}
	var out []*release.Release
	for _, f := range found {
		if rel, ok := f.(*release.Release); ok && rel.Info != nil {
			out = append(out, rel)
		}
	}
	return out, nil
}

// releaseHealth reads every object of the release's manifest from the
// cluster and combines their kstatus verdicts.
func releaseHealth(ctx context.Context, c Clients, rel *release.Release) (Health, []string) {
	switch rel.Info.Status {
	case rcommon.StatusFailed:
		return Unhealthy, []string{"last Helm operation failed: " + rel.Info.Description}
	case rcommon.StatusPendingInstall, rcommon.StatusPendingUpgrade, rcommon.StatusPendingRollback, rcommon.StatusUninstalling:
		return Progressing, []string{"Helm operation in progress: " + string(rel.Info.Status)}
	}
	objects, err := manifestObjects(rel.Manifest)
	if err != nil {
		return Unknown, []string{err.Error()}
	}
	health := Healthy
	var problems []string
	worse := func(h Health) {
		rank := map[Health]int{Healthy: 0, Unknown: 1, Progressing: 2, Missing: 3, Unhealthy: 4}
		if rank[h] > rank[health] {
			health = h
		}
	}
	for _, obj := range objects {
		h, msg := objectHealth(ctx, c, obj, rel.Namespace)
		worse(h)
		if h != Healthy {
			problems = append(problems, fmt.Sprintf("%s %s: %s", obj.GetKind(), objectName(obj), msg))
		}
	}
	return health, problems
}

func objectName(u *unstructured.Unstructured) string {
	if u.GetNamespace() != "" {
		return u.GetNamespace() + "/" + u.GetName()
	}
	return u.GetName()
}

func manifestObjects(manifest string) ([]*unstructured.Unstructured, error) {
	docs := releaseutil.SplitManifests(manifest)
	keys := make([]string, 0, len(docs))
	for k := range docs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []*unstructured.Unstructured
	for _, k := range keys {
		var m map[string]any
		if err := yaml.Unmarshal([]byte(docs[k]), &m); err != nil {
			return nil, fmt.Errorf("parsing release manifest: %w", err)
		}
		if len(m) == 0 {
			continue
		}
		out = append(out, &unstructured.Unstructured{Object: m})
	}
	return out, nil
}

func objectHealth(ctx context.Context, c Clients, obj *unstructured.Unstructured, releaseNS string) (Health, string) {
	gvk := obj.GroupVersionKind()
	mapping, err := c.Mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		return Unknown, "unknown kind: " + err.Error()
	}
	var ri dynamic.ResourceInterface = c.Dynamic.Resource(mapping.Resource)
	if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
		ns := obj.GetNamespace()
		if ns == "" {
			ns = releaseNS
			obj.SetNamespace(ns)
		}
		ri = c.Dynamic.Resource(mapping.Resource).Namespace(ns)
	}
	live, err := ri.Get(ctx, obj.GetName(), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return Missing, "not found in the cluster"
	}
	if err != nil {
		return Unknown, err.Error()
	}
	res, err := status.Compute(live)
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
	case status.NotFoundStatus:
		return Missing, res.Message
	default:
		return Unknown, res.Message
	}
}
