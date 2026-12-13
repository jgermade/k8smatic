// Package stackstore keeps the stack file the web UI compares and applies:
// a file on disk for `k8smatic ui -f`, read-only from the browser, or a
// ConfigMap in the cluster for the in-cluster UI, which signed-in users edit.
// ConfigMap reads and writes use the client they are given: the web UI's
// impersonated one, so the cluster's RBAC and audit log see the user.
package stackstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/jgermade/k8smatic/internal/stack"
)

// Where the in-cluster stack lives.
const (
	ConfigMapName = "k8smatic-stack"
	Key           = "stack.yaml"
)

// Sources of a Doc.
const (
	SourceNone    = "none"
	SourceFile    = "file"
	SourceCluster = "cluster"
)

// Doc is the stack as the editor shows it.
type Doc struct {
	Source   string `json:"source"`
	Editable bool   `json:"editable"`
	// Location is the file path or namespace/ConfigMap.
	Location string `json:"location,omitempty"`
	// Exists is false when there is no stack yet; Text is then a starting
	// point.
	Exists bool   `json:"exists"`
	Text   string `json:"text"`
	// Version is the ConfigMap's resourceVersion: a save must name the
	// version it was edited from.
	Version string `json:"version,omitempty"`
}

var (
	// ErrNoStack: there is no stack to compare or apply.
	ErrNoStack = errors.New("no stack yet: write one in the Stack page")
	// ErrConflict: the stack changed since it was loaded.
	ErrConflict = errors.New("the stack was changed by someone else since you opened it: reload it and apply your edits again")
	// ErrReadOnly: the stack is a file on the UI's machine.
	ErrReadOnly = errors.New("this stack is a file on the machine running k8smatic ui: edit it there")
)

// InvalidError lists everything wrong with a stack that was not saved.
type InvalidError struct {
	Problems []string
}

func (e *InvalidError) Error() string {
	return "the stack is not valid: " + strings.Join(e.Problems, "; ")
}

// Reserved are stack names the in-cluster stack cannot take: `k8smatic
// install` manages k8smatic's own releases under this name.
var Reserved = []string{"k8smatic"}

// Starter is the text offered when the cluster has no stack yet.
const Starter = `apiVersion: k8smatic/v1
kind: Stack
metadata:
  name: main
# Charts come from repositories or OCI registries, and values are written
# inline: the stack is stored in a ConfigMap, so it must hold no secrets.
repositories: []
#  - name: bitnami
#    url: https://charts.bitnami.com/bitnami
releases: []
#  - name: blog
#    namespace: blog
#    chart: bitnami/ghost
#    version: 22.1.0
#    values:
#      replicaCount: 1
`

// ParseInCluster parses and validates a stack meant for the cluster.
func ParseInCluster(text string) (*stack.Stack, error) {
	s, err := stack.Parse([]byte(text))
	if err == nil {
		err = s.ValidateInCluster(Reserved...)
	}
	if err != nil {
		return nil, &InvalidError{Problems: problems(err)}
	}
	return s, nil
}

func problems(err error) []string {
	var out []string
	for _, line := range strings.Split(err.Error(), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// File reads a stack file. It is read again on every use, so edits on disk
// show up at the next comparison.
type File struct{ Path string }

func (f File) Read() (Doc, error) {
	d := Doc{Source: SourceFile, Location: f.Path}
	data, err := os.ReadFile(f.Path)
	if err != nil {
		return d, err
	}
	d.Exists, d.Text = true, string(data)
	return d, nil
}

func (f File) Load() (*stack.Stack, error) { return stack.Load(f.Path) }

// ConfigMap is the in-cluster stack.
type ConfigMap struct{ Namespace string }

func (c ConfigMap) location() string { return c.Namespace + "/" + ConfigMapName }

// Read returns the stack, or the starter text when there is none.
func (c ConfigMap) Read(ctx context.Context, kube kubernetes.Interface) (Doc, error) {
	d := Doc{Source: SourceCluster, Editable: true, Location: c.location()}
	cm, err := kube.CoreV1().ConfigMaps(c.Namespace).Get(ctx, ConfigMapName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		d.Text = Starter
		return d, nil
	}
	if err != nil {
		return d, err
	}
	d.Exists, d.Text, d.Version = true, cm.Data[Key], cm.ResourceVersion
	return d, nil
}

// Load parses the stored stack (ErrNoStack when there is none).
func (c ConfigMap) Load(ctx context.Context, kube kubernetes.Interface) (*stack.Stack, error) {
	d, err := c.Read(ctx, kube)
	if err != nil {
		return nil, err
	}
	if !d.Exists {
		return nil, ErrNoStack
	}
	s, err := ParseInCluster(d.Text)
	if err != nil {
		return nil, fmt.Errorf("the stored stack (%s): %w", c.location(), err)
	}
	return s, nil
}

// Save validates and stores the text. version is the one the text was edited
// from ("" for a stack that did not exist).
func (c ConfigMap) Save(ctx context.Context, kube kubernetes.Interface, text, version string) (Doc, error) {
	if _, err := ParseInCluster(text); err != nil {
		return Doc{}, err
	}
	cms := kube.CoreV1().ConfigMaps(c.Namespace)
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name: ConfigMapName, Namespace: c.Namespace, ResourceVersion: version,
			Labels: map[string]string{"app.kubernetes.io/managed-by": "k8smatic"},
		},
		Data: map[string]string{Key: text},
	}
	var err error
	if version == "" {
		cm, err = cms.Create(ctx, cm, metav1.CreateOptions{FieldManager: "k8smatic-ui"})
	} else {
		cm, err = cms.Update(ctx, cm, metav1.UpdateOptions{FieldManager: "k8smatic-ui"})
	}
	if apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err) {
		return Doc{}, ErrConflict
	}
	if err != nil {
		return Doc{}, err
	}
	return Doc{Source: SourceCluster, Editable: true, Location: c.location(), Exists: true,
		Text: cm.Data[Key], Version: cm.ResourceVersion}, nil
}
