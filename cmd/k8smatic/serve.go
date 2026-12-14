package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/jgermade/k8smatic/internal/auth"
	"github.com/jgermade/k8smatic/internal/server"
	"github.com/jgermade/k8smatic/internal/stackstore"
	"github.com/jgermade/k8smatic/internal/web"
)

// Names of the in-cluster objects; shared by serve and install.
const (
	inClusterNamespace = "k8smatic"
	authSecretName     = "k8smatic-auth"
	setupSecretName    = "k8smatic-setup"
	// tunnelPort is the local port of `ssh -L` when there is no domain.
	tunnelPort = "7988"
)

// Replaced in tests.
var (
	inClusterKube = func() (kubernetes.Interface, error) {
		cfg, err := rest.InClusterConfig()
		if err != nil {
			return nil, err
		}
		return kubernetes.NewForConfig(cfg)
	}
	setupPoll = 5 * time.Second
)

func runServe(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	namespace := fs.String("namespace", envOr("POD_NAMESPACE", inClusterNamespace), "namespace of the auth Secrets")
	listen := fs.String("listen", ":8080", "address to listen on")
	baseURL := fs.String("base-url", "", "public URL of the UI: https://<domain>, or http://localhost:"+tunnelPort+" through an SSH tunnel")
	cache := fs.String("cache-dir", filepath.Join(os.TempDir(), "k8smatic"), "Helm cache directory")
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: k8smatic serve --base-url URL [flags]\n\n"+
			"Serves the web UI from inside the cluster (in-cluster mode), as deployed by\n"+
			"`k8smatic install`. Users and settings are kept in a Secret; the setup link\n"+
			"comes from the installer, never from the logs.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	u, err := url.Parse(*baseURL)
	if fs.NArg() != 0 || err != nil || u.Host == "" || u.Path != "" && u.Path != "/" ||
		u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == "localhost") {
		fmt.Fprintln(stderr, "error: --base-url must be https://<domain> or http://localhost:<port>")
		return 2
	}
	base := u.Scheme + "://" + u.Host

	log := slog.New(slog.NewJSONHandler(stderr, nil))
	kube, err := inClusterKube()
	if err != nil {
		fmt.Fprintf(stderr, "error: connecting to the cluster: %v\n", err)
		return 1
	}
	svc, err := auth.New(ctx, &auth.SecretStore{Client: kube, Namespace: *namespace, Name: authSecretName}, auth.Options{
		Mailer: uiMailer, Audit: &auth.WriterAuditor{W: stdout}, BaseURL: base,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	go watchSetupToken(ctx, kube, *namespace, svc, log)

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	handler := server.New(server.Options{
		Auth: svc,
		// No kubeconfig: in-cluster config. The stack is a ConfigMap next to
		// the auth Secrets, edited from the UI.
		Cluster: &uiCluster{cacheDir: *cache, log: log, stacks: clusterStack{stackstore.ConfigMap{Namespace: *namespace}}},
		UI:      web.Handler(),
		Hosts:   []string{u.Host},
		Secure:  u.Scheme == "https",
		Logger:  log,
	})
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	log.Info("serving the k8smatic UI", "url", base, "listen", ln.Addr().String(), "setup", svc.SetupRequired())
	uiStarted(ln.Addr().String())

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdown)
	return 0
}

// watchSetupToken loads the setup token hash the installer stored, and
// reloads it while setup is pending, so a new link works without a restart.
func watchSetupToken(ctx context.Context, kube kubernetes.Interface, namespace string, svc *auth.Service, log *slog.Logger) {
	for {
		if !svc.SetupRequired() {
			return
		}
		hash, expires, ok, err := auth.ReadSetupSecret(ctx, kube, namespace, setupSecretName)
		switch {
		case err != nil:
			log.Warn("reading the setup Secret failed", "err", err)
		case ok:
			svc.UseSetupToken(hash, expires)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(setupPoll):
		}
	}
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
