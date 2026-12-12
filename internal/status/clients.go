package status

import (
	"fmt"

	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/jgermade/k8smatic/internal/apply"
)

// NewClients connects to the cluster in kubeconfig.
func NewClients(kubeconfig, cacheDir string) (Clients, error) {
	return NewClientsAs(kubeconfig, cacheDir, rest.ImpersonationConfig{})
}

// NewClientsAs is NewClients acting as another identity through Kubernetes
// impersonation.
func NewClientsAs(kubeconfig, cacheDir string, as rest.ImpersonationConfig) (Clients, error) {
	cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		return Clients{}, fmt.Errorf("loading kubeconfig: %w", err)
	}
	// status reads every object of every release; client-go's default limit
	// (5 requests/s) would make it take tens of seconds.
	cfg.QPS, cfg.Burst = 50, 100
	cfg.Impersonate = as
	kube, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return Clients{}, err
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return Clients{}, err
	}
	h, err := apply.NewHelmAs(kubeconfig, cacheDir, as)
	if err != nil {
		return Clients{}, err
	}
	return Clients{
		Kube:    kube,
		Dynamic: dyn,
		Mapper:  restmapper.NewDeferredDiscoveryRESTMapper(memory.NewMemCacheClient(kube.Discovery())),
		Helm:    h.Config,
		Server:  cfg.Host,
	}, nil
}
