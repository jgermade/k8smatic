package stackstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

const valid = "apiVersion: k8smatic/v1\nkind: Stack\nmetadata: {name: main}\n" +
	"repositories: [{name: r, url: \"https://charts.example.com\"}]\n" +
	"releases: [{name: web, namespace: apps, chart: r/web, version: 1.0.0}]\n"

func TestStarterIsValid(t *testing.T) {
	if _, err := ParseInCluster(Starter); err != nil {
		t.Fatal(err)
	}
}

func TestConfigMap(t *testing.T) {
	ctx := context.Background()
	kube := fake.NewClientset()
	c := ConfigMap{Namespace: "k8smatic"}

	d, err := c.Read(ctx, kube)
	if err != nil || d.Exists || d.Text != Starter || !d.Editable || d.Location != "k8smatic/k8smatic-stack" {
		t.Fatalf("empty: %+v %v", d, err)
	}
	if _, err := c.Load(ctx, kube); !errors.Is(err, ErrNoStack) {
		t.Errorf("load empty: %v", err)
	}

	// Invalid text is refused with every problem, and nothing is stored.
	_, err = c.Save(ctx, kube, strings.Replace(valid, "r/web", "./web", 1)+"bogus: 1\n", "")
	var inv *InvalidError
	if !errors.As(err, &inv) || len(inv.Problems) == 0 {
		t.Fatalf("invalid: %v", err)
	}
	_, err = c.Save(ctx, kube, strings.Replace(valid, "r/web", "./web", 1), "")
	if !errors.As(err, &inv) || !strings.Contains(inv.Problems[0], "local charts") {
		t.Fatalf("local chart: %v", err)
	}
	if d, _ := c.Read(ctx, kube); d.Exists {
		t.Fatal("invalid stack stored")
	}

	d, err = c.Save(ctx, kube, valid, "")
	if err != nil || !d.Exists || d.Text != valid {
		t.Fatalf("create: %+v %v", d, err)
	}
	s, err := c.Load(ctx, kube)
	if err != nil || s.Metadata.Name != "main" || len(s.Releases) != 1 {
		t.Fatalf("load: %+v %v", s, err)
	}
	cm, _ := kube.CoreV1().ConfigMaps("k8smatic").Get(ctx, ConfigMapName, metav1.GetOptions{})
	if cm.Labels["app.kubernetes.io/managed-by"] != "k8smatic" {
		t.Errorf("labels: %v", cm.Labels)
	}

	// Creating again (someone else created it meanwhile) is a conflict.
	if _, err := c.Save(ctx, kube, valid, ""); !errors.Is(err, ErrConflict) {
		t.Errorf("second create: %v", err)
	}
	// So is an update from an old version.
	kube.PrependReactor("update", "configmaps", func(a ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, ConfigMapName, errors.New("old"))
	})
	if _, err := c.Save(ctx, kube, valid, "1"); !errors.Is(err, ErrConflict) {
		t.Errorf("stale update: %v", err)
	}
}

func TestFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stack.yaml")
	os.WriteFile(path, []byte(valid), 0o644)
	d, err := File{Path: path}.Read()
	if err != nil || d.Editable || !d.Exists || d.Source != SourceFile || d.Text != valid {
		t.Fatalf("read: %+v %v", d, err)
	}
	if s, err := (File{Path: path}).Load(); err != nil || s.Metadata.Name != "main" {
		t.Fatalf("load: %v", err)
	}
}
