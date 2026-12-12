package graph

import (
	"context"
	"fmt"
	"slices"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/tools/cache"
)

// Resources are the kinds the graph watches. Secrets and ConfigMaps are left
// out on purpose: the graph never holds secret data, and config objects would
// bury the workloads.
var Resources = []schema.GroupVersionResource{
	{Version: "v1", Resource: "pods"},
	{Version: "v1", Resource: "services"},
	{Version: "v1", Resource: "persistentvolumeclaims"},
	{Group: "apps", Version: "v1", Resource: "deployments"},
	{Group: "apps", Version: "v1", Resource: "replicasets"},
	{Group: "apps", Version: "v1", Resource: "statefulsets"},
	{Group: "apps", Version: "v1", Resource: "daemonsets"},
	{Group: "batch", Version: "v1", Resource: "jobs"},
	{Group: "batch", Version: "v1", Resource: "cronjobs"},
	{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"},
	{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gateways"},
	{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "httproutes"},
	{Group: "traefik.io", Version: "v1alpha1", Resource: "ingressroutes"},
}

// Timing of snapshots: one is built Quiet after the last change, and at
// least every MaxWait while changes keep coming.
var (
	Quiet   = 300 * time.Millisecond
	MaxWait = 2 * time.Second
)

// Watch keeps the graph of the cluster behind dyn up to date: it lists and
// watches Resources and calls emit with a new snapshot after changes settle.
// Kinds the identity cannot list, or the cluster does not serve, are skipped
// and named in Graph.Missing. It blocks until ctx is done; it returns an
// error only if nothing can be watched.
func Watch(ctx context.Context, dyn dynamic.Interface, emit func(Graph)) error {
	var missing []string
	var usable []schema.GroupVersionResource
	for _, gvr := range Resources {
		// A cheap probe, so a forbidden or absent kind does not leave an
		// informer retrying (and logging) forever.
		if _, err := dyn.Resource(gvr).List(ctx, metav1.ListOptions{Limit: 1}); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			missing = append(missing, gvr.GroupResource().String())
			continue
		}
		usable = append(usable, gvr)
	}
	if len(usable) == 0 {
		return fmt.Errorf("cannot list any resource kind (%d tried)", len(Resources))
	}

	changed := make(chan struct{}, 1)
	notify := func(any) {
		select {
		case changed <- struct{}{}:
		default:
		}
	}
	handler := cache.ResourceEventHandlerFuncs{
		AddFunc:    notify,
		UpdateFunc: func(_, o any) { notify(o) },
		DeleteFunc: notify,
	}

	factory := dynamicinformer.NewDynamicSharedInformerFactory(dyn, 0)
	var informers []cache.SharedIndexInformer
	for _, gvr := range usable {
		inf := factory.ForResource(gvr).Informer()
		if err := inf.SetTransform(slim); err != nil {
			return err
		}
		if _, err := inf.AddEventHandler(handler); err != nil {
			return err
		}
		informers = append(informers, inf)
	}
	factory.Start(ctx.Done())
	defer factory.Shutdown()
	for gvr, ok := range factory.WaitForCacheSync(ctx.Done()) {
		if !ok && ctx.Err() == nil {
			return fmt.Errorf("syncing %s", gvr.Resource)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	snapshot := func() {
		var objs []*unstructured.Unstructured
		for _, inf := range informers {
			for _, o := range inf.GetStore().List() {
				if u, ok := o.(*unstructured.Unstructured); ok {
					objs = append(objs, u)
				}
			}
		}
		g := Build(objs)
		g.Missing = slices.Clone(missing)
		emit(g)
	}
	snapshot()
	// Drain the notifications of the initial list.
	select {
	case <-changed:
	default:
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		}
		quiet := time.NewTimer(Quiet)
		deadline := time.NewTimer(MaxWait)
	settle:
		for {
			select {
			case <-ctx.Done():
				quiet.Stop()
				deadline.Stop()
				return nil
			case <-changed:
				quiet.Reset(Quiet)
			case <-quiet.C:
				break settle
			case <-deadline.C:
				break settle
			}
		}
		quiet.Stop()
		deadline.Stop()
		snapshot()
	}
}

// slim drops what the graph never reads, to keep the informer caches small.
func slim(obj any) (any, error) {
	if u, ok := obj.(*unstructured.Unstructured); ok {
		u.SetManagedFields(nil)
		if a := u.GetAnnotations(); a != nil {
			delete(a, "kubectl.kubernetes.io/last-applied-configuration")
			u.SetAnnotations(a)
		}
	}
	return obj, nil
}
