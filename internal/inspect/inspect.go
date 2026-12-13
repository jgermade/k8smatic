// Package inspect reads what the graph's details panel shows about an object:
// its events, a Pod's recent logs and a Helm release's values. Everything is
// read-only and runs with the caller's (impersonated) clients.
package inspect

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"helm.sh/helm/v4/pkg/action"
	release "helm.sh/helm/v4/pkg/release/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/yaml"
)

// Ref names an object like a graph node ID: group/Kind/namespace/name.
type Ref struct {
	Group, Kind, Namespace, Name string
}

// ParseRef reads a graph node ID ("core" for the core group).
func ParseRef(id string) (Ref, error) {
	parts := strings.Split(id, "/")
	if len(parts) != 4 || parts[1] == "" || parts[3] == "" {
		return Ref{}, fmt.Errorf("invalid object id %q", id)
	}
	g := parts[0]
	if g == "core" {
		g = ""
	}
	return Ref{Group: g, Kind: parts[1], Namespace: parts[2], Name: parts[3]}, nil
}

// MaxRefs bounds how many objects one events request may name.
const MaxRefs = 50

// Event is one Kubernetes event about an object.
type Event struct {
	ID      string    `json:"id"`     // the Event's UID (or name)
	Object  string    `json:"object"` // Kind/name
	Type    string    `json:"type"`   // Normal or Warning
	Reason  string    `json:"reason"`
	Message string    `json:"message"`
	Count   int32     `json:"count"`
	Last    time.Time `json:"last"`
}

// Events returns the events about the objects, newest first, at most limit.
func Events(ctx context.Context, kube kubernetes.Interface, refs []Ref, limit int) ([]Event, error) {
	if len(refs) > MaxRefs {
		return nil, fmt.Errorf("too many objects (%d, at most %d)", len(refs), MaxRefs)
	}
	out := []Event{}
	for _, r := range refs {
		sel := fields.Set{"involvedObject.kind": r.Kind, "involvedObject.name": r.Name}
		list, err := kube.CoreV1().Events(r.Namespace).List(ctx, metav1.ListOptions{FieldSelector: sel.String()})
		if err != nil {
			return nil, fmt.Errorf("listing events of %s/%s: %w", r.Kind, r.Name, err)
		}
		for _, e := range list.Items {
			// The selector does the filtering on a real API server; this
			// keeps the result right wherever it is not applied.
			if e.InvolvedObject.Kind != r.Kind || e.InvolvedObject.Name != r.Name {
				continue
			}
			if gv := e.InvolvedObject.APIVersion; r.Group != "" && !strings.HasPrefix(gv, r.Group+"/") {
				continue
			}
			id := string(e.UID)
			if id == "" {
				id = e.Namespace + "/" + e.Name
			}
			out = append(out, Event{
				ID:      id,
				Object:  r.Kind + "/" + r.Name,
				Type:    e.Type,
				Reason:  e.Reason,
				Message: e.Message,
				Count:   max(e.Count, 1),
				Last:    lastSeen(e),
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Last.After(out[j].Last) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func lastSeen(e corev1.Event) time.Time {
	switch {
	case !e.LastTimestamp.IsZero():
		return e.LastTimestamp.Time
	case e.Series != nil && !e.Series.LastObservedTime.IsZero():
		return e.Series.LastObservedTime.Time
	case !e.EventTime.IsZero():
		return e.EventTime.Time
	default:
		return e.CreationTimestamp.Time
	}
}

// Log limits: the panel shows recent lines, not a log archive.
const (
	MaxTail  = 2000
	MaxBytes = 512 << 10
)

// Logs is the tail of one container's log.
type Logs struct {
	Containers []string `json:"containers"`
	Container  string   `json:"container"`
	Text       string   `json:"text"`
	// Truncated is set when the byte limit cut the text.
	Truncated bool `json:"truncated"`
	// Unavailable says why there is no log (e.g. the container has not
	// started yet).
	Unavailable string `json:"unavailable,omitempty"`
}

// ErrNoContainer is returned for a container the Pod does not have.
var ErrNoContainer = errors.New("no such container")

// PodLogs reads the last tail lines of a container (the first one when
// container is empty), including init containers.
func PodLogs(ctx context.Context, kube kubernetes.Interface, namespace, pod, container string, tail int64) (Logs, error) {
	p, err := kube.CoreV1().Pods(namespace).Get(ctx, pod, metav1.GetOptions{})
	if err != nil {
		return Logs{}, err
	}
	var names []string
	for _, c := range p.Spec.InitContainers {
		names = append(names, c.Name)
	}
	for _, c := range p.Spec.Containers {
		names = append(names, c.Name)
	}
	if container == "" && len(p.Spec.Containers) > 0 {
		container = p.Spec.Containers[0].Name
	}
	if !slices.Contains(names, container) {
		return Logs{}, fmt.Errorf("%w: %q", ErrNoContainer, container)
	}
	tail = min(max(tail, 1), MaxTail)
	limit := int64(MaxBytes + 1)
	rc, err := kube.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{
		Container: container, TailLines: &tail, LimitBytes: &limit, Timestamps: true,
	}).Stream(ctx)
	if err != nil {
		return Logs{Containers: names, Container: container}, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, limit))
	if err != nil {
		return Logs{}, err
	}
	l := Logs{Containers: names, Container: container, Text: string(b)}
	if len(b) > MaxBytes {
		l.Text, l.Truncated = string(b[:MaxBytes]), true
	}
	return l, nil
}

// Release is what the panel shows about a Helm release.
type Release struct {
	Name       string    `json:"name"`
	Namespace  string    `json:"namespace"`
	Chart      string    `json:"chart"`
	Version    string    `json:"version"`
	AppVersion string    `json:"appVersion,omitempty"`
	Revision   int       `json:"revision"`
	Status     string    `json:"status"`
	Updated    time.Time `json:"updated"`
	// Values are the user-supplied values as YAML, with secret-looking
	// keys masked; Masked lists their paths.
	Values string   `json:"values"`
	Masked []string `json:"masked,omitempty"`
}

// ReleaseInfo reads the latest revision of a release. cfg must be bound to
// the release's namespace.
func ReleaseInfo(cfg *action.Configuration, name string) (Release, error) {
	r, err := action.NewGet(cfg).Run(name)
	if err != nil {
		return Release{}, err
	}
	rel, ok := r.(*release.Release)
	if !ok || rel == nil {
		return Release{}, fmt.Errorf("release %s: unexpected type %T", name, r)
	}
	out := Release{Name: rel.Name, Namespace: rel.Namespace, Revision: rel.Version}
	if rel.Chart != nil && rel.Chart.Metadata != nil {
		out.Chart, out.Version, out.AppVersion = rel.Chart.Metadata.Name, rel.Chart.Metadata.Version, rel.Chart.Metadata.AppVersion
	}
	if rel.Info != nil {
		out.Status = rel.Info.Status.String()
		out.Updated = rel.Info.LastDeployed
	}
	values := map[string]any{}
	if rel.Config != nil {
		values = rel.Config
	}
	masked := Mask(values, "")
	slices.Sort(masked)
	b, err := yaml.Marshal(values)
	if err != nil {
		return Release{}, err
	}
	out.Values, out.Masked = string(b), masked
	return out, nil
}

// Hidden replaces masked values.
const Hidden = "(hidden by k8smatic)"

// sensitive matches keys whose values are likely secrets. It errs on the side
// of hiding: the panel is for reading structure, `helm get values` is there
// for the real thing.
var sensitive = regexp.MustCompile(`(?i)(pass(word|wd|phrase)?|secret|token|credential|auth|private|cert|key|salt|dsn|connection_?string|webhook)`)

// Mask replaces, in place, every scalar under a sensitive key with Hidden
// and returns the masked paths. A sensitive key hides its whole subtree.
func Mask(v any, path string) []string {
	var out []string
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			p := join(path, k)
			if sensitive.MatchString(k) {
				if hideAll(t, k) {
					out = append(out, p)
				}
				continue
			}
			out = append(out, Mask(child, p)...)
		}
	case []any:
		for i, child := range t {
			out = append(out, Mask(child, fmt.Sprintf("%s[%d]", path, i))...)
		}
	}
	return out
}

// hideAll replaces m[k] by Hidden unless it is empty (nothing to hide).
func hideAll(m map[string]any, k string) bool {
	switch v := m[k].(type) {
	case nil:
		return false
	case string:
		if v == "" {
			return false
		}
	case bool:
		return false // a switch like "auth: true" is not a secret
	case map[string]any:
		if len(v) == 0 {
			return false
		}
	case []any:
		if len(v) == 0 {
			return false
		}
	}
	m[k] = Hidden
	return true
}

func join(path, k string) string {
	if path == "" {
		return k
	}
	return path + "." + k
}
