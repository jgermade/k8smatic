// Package actions runs the graph's node actions: restart a workload, scale
// it, delete a Pod. Every call goes through the client it is given, which the
// web UI builds for the signed-in user (impersonation), so Kubernetes RBAC
// and its audit log see that user.
package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

// FieldManager names k8smatic's UI in the objects' managed fields.
const FieldManager = "k8smatic-ui"

// MaxReplicas bounds scale requests; a typo should not start 10000 Pods.
const MaxReplicas = 100

// Kind of action.
type Kind string

const (
	Restart   Kind = "restart"
	Scale     Kind = "scale"
	DeletePod Kind = "delete"
)

// Request names an action and its object.
type Request struct {
	Action    Kind   `json:"action"`
	Group     string `json:"group"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Replicas is required for scale.
	Replicas *int32 `json:"replicas,omitempty"`
}

// Result says what happened.
type Result struct {
	Message string `json:"message"`
	// Warning is set when the change will not last: a Helm-managed object
	// scaled by hand goes back to the stack file on the next apply.
	Warning string `json:"warning,omitempty"`
}

// ErrInvalid marks requests refused before reaching the cluster.
var ErrInvalid = errors.New("invalid action")

type target struct {
	gvr     schema.GroupVersionResource
	restart bool
	scale   bool
}

// targets are the kinds actions apply to; anything else is refused.
var targets = map[string]target{
	"apps/Deployment":  {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, restart: true, scale: true},
	"apps/StatefulSet": {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}, restart: true, scale: true},
	"apps/DaemonSet":   {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}, restart: true},
	"apps/ReplicaSet":  {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}, scale: true},
	"/Pod":             {gvr: schema.GroupVersionResource{Version: "v1", Resource: "pods"}},
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Check validates a request without touching the cluster.
func Check(r Request) error {
	_, err := check(r)
	return err
}

func check(r Request) (target, error) {
	if r.Namespace == "" || r.Name == "" {
		return target{}, invalid("namespace and name are required")
	}
	t, ok := targets[r.Group+"/"+r.Kind]
	switch {
	case !ok:
		return t, invalid("%s is not supported", r.Kind)
	case r.Action == Restart && !t.restart:
		return t, invalid("a %s cannot be restarted", r.Kind)
	case r.Action == Scale && !t.scale:
		return t, invalid("a %s cannot be scaled", r.Kind)
	case r.Action == Scale && (r.Replicas == nil || *r.Replicas < 0 || *r.Replicas > MaxReplicas):
		return t, invalid("replicas must be between 0 and %d", MaxReplicas)
	case r.Action == DeletePod && r.Kind != "Pod":
		return t, invalid("only Pods can be deleted here")
	case r.Action != Restart && r.Action != Scale && r.Action != DeletePod:
		return t, invalid("unknown action %q", r.Action)
	}
	return t, nil
}

// Run performs the action.
func Run(ctx context.Context, dyn dynamic.Interface, r Request, now time.Time) (Result, error) {
	t, err := check(r)
	if err != nil {
		return Result{}, err
	}
	res := dyn.Resource(t.gvr).Namespace(r.Namespace)
	what := r.Kind + " " + r.Namespace + "/" + r.Name
	switch r.Action {
	case Restart:
		// What `kubectl rollout restart` does: a new template annotation makes
		// the controller replace the Pods. The chart does not set it, so
		// apply keeps it and diff does not report it.
		patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"template": map[string]any{"metadata": map[string]any{
			"annotations": map[string]string{"kubectl.kubernetes.io/restartedAt": now.UTC().Format(time.RFC3339)},
		}}}})
		if _, err := res.Patch(ctx, r.Name, types.MergePatchType, patch, metav1.PatchOptions{FieldManager: FieldManager}); err != nil {
			return Result{}, err
		}
		return Result{Message: what + " is restarting: its Pods are replaced one by one."}, nil
	case Scale:
		obj, err := res.Get(ctx, r.Name, metav1.GetOptions{})
		if err != nil {
			return Result{}, err
		}
		patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"replicas": *r.Replicas}})
		if _, err := res.Patch(ctx, r.Name, types.MergePatchType, patch, metav1.PatchOptions{FieldManager: FieldManager}, "scale"); err != nil {
			return Result{}, err
		}
		out := Result{Message: fmt.Sprintf("%s scaled to %d.", what, *r.Replicas)}
		if rel := obj.GetAnnotations()["meta.helm.sh/release-name"]; rel != "" {
			out.Warning = fmt.Sprintf("This is temporary: %s belongs to Helm release %s/%s. If its chart sets the replicas, the next `k8smatic apply` puts them back. To keep this number, change the stack file.",
				what, obj.GetAnnotations()["meta.helm.sh/release-namespace"], rel)
		}
		return out, nil
	default: // DeletePod
		if err := res.Delete(ctx, r.Name, metav1.DeleteOptions{}); err != nil {
			return Result{}, err
		}
		return Result{Message: what + " deleted. Its controller, if it has one, starts a new one."}, nil
	}
}
