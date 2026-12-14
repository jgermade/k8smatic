package server

import (
	"context"
	"fmt"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Kubernetes groups that web users are impersonated into.
const (
	GroupOwners = "k8smatic:owners"
	GroupAdmins = "k8smatic:admins"
)

// EnsureBindings creates the ClusterRoleBindings that give the web groups
// their cluster permissions, when they do not exist. Both start bound to
// cluster-admin (STACK.md: admins operate the cluster; what separates them
// from owners is user management, which k8smatic enforces itself). Existing
// bindings are left alone, so an operator can narrow k8smatic:admins with
// kubectl and k8smatic will not undo it.
func EnsureBindings(ctx context.Context, kube kubernetes.Interface) ([]string, error) {
	var created []string
	for _, group := range []string{GroupOwners, GroupAdmins} {
		b := &rbacv1.ClusterRoleBinding{
			ObjectMeta: metav1.ObjectMeta{
				Name:   group,
				Labels: map[string]string{"app.kubernetes.io/managed-by": "k8smatic"},
			},
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "cluster-admin"},
			Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: rbacv1.GroupKind, Name: group}},
		}
		_, err := kube.RbacV1().ClusterRoleBindings().Create(ctx, b, metav1.CreateOptions{})
		switch {
		case err == nil:
			created = append(created, group)
		case apierrors.IsAlreadyExists(err):
		default:
			return created, fmt.Errorf("creating ClusterRoleBinding %s: %w", group, err)
		}
	}
	return created, nil
}
