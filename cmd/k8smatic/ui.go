package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/jgermade/k8smatic/internal/actions"
	"github.com/jgermade/k8smatic/internal/apply"
	"github.com/jgermade/k8smatic/internal/auth"
	"github.com/jgermade/k8smatic/internal/graph"
	"github.com/jgermade/k8smatic/internal/inspect"
	"github.com/jgermade/k8smatic/internal/server"
	"github.com/jgermade/k8smatic/internal/stack"
	"github.com/jgermade/k8smatic/internal/stackstore"
	"github.com/jgermade/k8smatic/internal/status"
	"github.com/jgermade/k8smatic/internal/web"
)

// Replaced in tests.
var (
	ensureBindings = func(ctx context.Context, kubeconfig string) ([]string, error) {
		cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
		if err != nil {
			return nil, err
		}
		kube, err := kubernetes.NewForConfig(cfg)
		if err != nil {
			return nil, err
		}
		return server.EnsureBindings(ctx, kube)
	}
	uiMailer  auth.Mailer = auth.SMTPMailer{}
	uiStarted             = func(addr string) {}
)

func runUI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("f", "", "stack file: its cluster, and compare the cluster with it (default: stack.yaml if it exists)")
	name := fs.String("name", "", "cluster name, when no stack file is used")
	kubeconfig := fs.String("kubeconfig", "", "kubeconfig (default: the one k8smatic init saved for the cluster)")
	listen := fs.String("listen", "127.0.0.1:7979", "address to listen on (loopback only)")
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: k8smatic ui [flags]\n\n"+
			"Serves the web UI on this machine (local mode). Sign-in is required; the first\n"+
			"run starts setup mode and prints a one-time setup link. Users and settings are\n"+
			"kept next to the cluster's kubeconfig, in a file only you can read.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	host, port, err := net.SplitHostPort(*listen)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		fmt.Fprintf(stderr, "error: --listen must be a loopback IP and port, like 127.0.0.1:7979 (got %q): "+
			"local mode has no TLS, so it never listens on the network\n", *listen)
		return 2
	}

	var s *stack.Stack
	path := *file
	if path == "" && *name == "" {
		if _, err := os.Stat("stack.yaml"); err == nil {
			path = "stack.yaml"
		}
	}
	if path != "" {
		if s, err = stack.Load(path); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if *name == "" {
			*name = s.Metadata.Name
		}
	}
	var source stackSource = noStack{}
	if path != "" {
		source = fileStack{stackstore.File{Path: path}}
	}
	if *name == "" {
		fmt.Fprintln(stderr, "error: pass -f stack.yaml or --name")
		return 2
	}
	if !nameRE.MatchString(*name) {
		fmt.Fprintf(stderr, "error: invalid cluster name %q\n", *name)
		return 2
	}
	cfgDir, err := configDir()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	dataDir := filepath.Join(cfgDir, *name)
	if *kubeconfig == "" {
		*kubeconfig = filepath.Join(dataDir, "kubeconfig")
	}
	if _, err := os.Stat(*kubeconfig); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(stderr, "error: no kubeconfig at %s: run k8smatic init or pass --kubeconfig\n", *kubeconfig)
		return 1
	}
	cache, err := cacheDir()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	log := slog.New(slog.NewTextHandler(stderr, nil))
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	base := "http://" + net.JoinHostPort("localhost", port)
	audit := &auth.FileAuditor{Path: filepath.Join(dataDir, "audit.jsonl"), OnError: func(err error) {
		log.Error("writing the audit log failed", "err", err)
	}}
	svc, err := auth.New(ctx, auth.FileStore{Path: filepath.Join(dataDir, "auth.json")}, auth.Options{
		Mailer: uiMailer, Audit: audit, BaseURL: base,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if created, err := ensureBindings(ctx, *kubeconfig); err != nil {
		log.Warn("could not set up the web users' cluster permissions; cluster views will fail until it works", "err", err)
	} else if len(created) > 0 {
		log.Info("created ClusterRoleBindings for the web users", "bindings", created)
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	addr := ln.Addr().String()
	// localhost, not the IP: browsers treat it as a secure context and
	// WebAuthn refuses IP addresses as relying party IDs.
	base = "http://" + net.JoinHostPort("localhost", portOf(addr))
	ui := web.Handler()
	if dir := os.Getenv(web.DevDirEnv); dir != "" {
		fmt.Fprintf(stderr, "Serving the web UI from %s (%s, development only).\n", dir, web.DevDirEnv)
		ui = web.DirHandler(dir)
	}
	var setupSMTP *server.SetupSMTP
	if hp := os.Getenv(web.DevSMTPEnv); hp != "" {
		host, port, err := net.SplitHostPort(hp)
		p, perr := strconv.Atoi(port)
		if err != nil || perr != nil {
			fmt.Fprintf(stderr, "error: %s=%q must be host:port\n", web.DevSMTPEnv, hp)
			return 2
		}
		setupSMTP = &server.SetupSMTP{Host: host, Port: p, Security: "none"}
	}
	handler := server.New(server.Options{
		SetupSMTP: setupSMTP,
		Auth:      svc,
		Cluster:   &uiCluster{kubeconfig: *kubeconfig, cacheDir: cache, stacks: source, log: log},
		UI:        ui,
		Hosts:     []string{addr, net.JoinHostPort("localhost", portOf(addr))},
		Logger:    log,
	})
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}

	fmt.Fprintf(stdout, "k8smatic UI for cluster %s at %s\n", *name, base)
	if svc.SetupRequired() {
		token, err := svc.NewSetupToken()
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		// Printed once and never logged: the fragment is not sent to the
		// server, so it does not end up in access logs either.
		fmt.Fprintf(stdout, "\nNo owner yet. Open this link within %v to set up the first owner and the mail server:\n\n    %s/#setup=%s\n\n",
			auth.SetupTokenTTL, base, token)
	}
	uiStarted(addr)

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

func portOf(addr string) string {
	_, p, _ := net.SplitHostPort(addr)
	return p
}

// newHelmAs and newClientsAs build clients for a web user; replaced in tests.
var (
	newHelmAs    = apply.NewHelmAs
	newClientsAs = status.NewClientsAs
)

// uiCluster connects to the cluster as each web user, keeping one set of
// clients per identity, and one shared graph watch per identity.
type uiCluster struct {
	kubeconfig, cacheDir string
	// stacks is where the stack comes from; nil means none.
	stacks stackSource
	log    *slog.Logger

	mu      sync.Mutex
	clients map[string]status.Clients
	// busy serializes applies and rollbacks.
	busy sync.Mutex
	hub  *graph.Hub
}

func (c *uiCluster) clientsFor(as rest.ImpersonationConfig) (status.Clients, error) {
	key := as.UserName + "\x00" + fmt.Sprint(as.Groups)
	c.mu.Lock()
	defer c.mu.Unlock()
	if cl, ok := c.clients[key]; ok {
		return cl, nil
	}
	cl, err := newClientsAs(c.kubeconfig, c.cacheDir, as)
	if err != nil {
		return status.Clients{}, err
	}
	if c.clients == nil {
		c.clients = map[string]status.Clients{}
	}
	c.clients[key] = cl
	return cl, nil
}

func (c *uiCluster) Status(ctx context.Context, as rest.ImpersonationConfig) (status.Report, error) {
	cl, err := c.clientsFor(as)
	if err != nil {
		return status.Report{}, err
	}
	s, err := c.loadStack(ctx, cl)
	if errors.Is(err, server.ErrNoStack) || errors.Is(err, stackstore.ErrNoStack) {
		s, err = nil, nil
	}
	if err != nil {
		return status.Report{}, err
	}
	return status.Get(ctx, cl, s)
}

func (c *uiCluster) source() stackSource {
	if c.stacks == nil {
		return noStack{}
	}
	return c.stacks
}

func (c *uiCluster) loadStack(ctx context.Context, cl status.Clients) (*stack.Stack, error) {
	return c.source().Load(ctx, cl)
}

// StackDoc and SaveStack back the Stack page.
func (c *uiCluster) StackDoc(ctx context.Context, as rest.ImpersonationConfig) (stackstore.Doc, error) {
	cl, err := c.clientsFor(as)
	if err != nil {
		return stackstore.Doc{}, err
	}
	return c.source().Doc(ctx, cl)
}

func (c *uiCluster) SaveStack(ctx context.Context, as rest.ImpersonationConfig, text, version string) (stackstore.Doc, error) {
	cl, err := c.clientsFor(as)
	if err != nil {
		return stackstore.Doc{}, err
	}
	return c.source().Save(ctx, cl, text, version)
}

func (c *uiCluster) Events(ctx context.Context, as rest.ImpersonationConfig, refs []inspect.Ref) ([]inspect.Event, error) {
	cl, err := c.clientsFor(as)
	if err != nil {
		return nil, err
	}
	return inspect.Events(ctx, cl.Kube, refs, 100)
}

func (c *uiCluster) Logs(ctx context.Context, as rest.ImpersonationConfig, namespace, pod, container string, tail int64) (inspect.Logs, error) {
	cl, err := c.clientsFor(as)
	if err != nil {
		return inspect.Logs{}, err
	}
	return inspect.PodLogs(ctx, cl.Kube, namespace, pod, container, tail)
}

func (c *uiCluster) Release(_ context.Context, as rest.ImpersonationConfig, namespace, name string) (inspect.Release, error) {
	cl, err := c.clientsFor(as)
	if err != nil {
		return inspect.Release{}, err
	}
	cfg, err := cl.Helm(namespace)
	if err != nil {
		return inspect.Release{}, err
	}
	return inspect.ReleaseInfo(cfg, name)
}

// Diff compares the cluster with the stack file as the web user: the Helm
// dry run and the server-side apply dry runs are impersonated too.
func (c *uiCluster) Diff(ctx context.Context, as rest.ImpersonationConfig) (server.Plan, error) {
	cl, err := c.clientsFor(as)
	if err != nil {
		return server.Plan{}, err
	}
	s, err := c.loadStack(ctx, cl)
	if err != nil {
		return server.Plan{}, err
	}
	h, err := newHelmAs(c.kubeconfig, c.cacheDir, as)
	if err != nil {
		return server.Plan{}, err
	}
	diffs, err := apply.Diff(ctx, h, apply.Objects{Dynamic: cl.Dynamic, Mapper: cl.Mapper}, s, apply.DiffOptions{Getenv: c.getenv()})
	if err != nil {
		return server.Plan{}, err
	}
	return server.NewPlan(s.Metadata.Name, diffs), nil
}

// getenv resolves `set: {env: ...}` entries: the UI process's environment
// for a local stack file, nothing in the cluster (ValidateInCluster refuses
// such entries there; this keeps the pod's environment out even so).
func (c *uiCluster) getenv() func(string) (string, bool) {
	if _, ok := c.source().(clusterStack); ok {
		return func(string) (string, bool) { return "", false }
	}
	return os.LookupEnv
}

// applyTimeout bounds an apply or rollback started from the UI. It runs
// detached from the request: a closed tab must not cut a Helm upgrade short.
const applyTimeout = 30 * time.Minute

func (c *uiCluster) Act(ctx context.Context, as rest.ImpersonationConfig, req actions.Request) (actions.Result, error) {
	cl, err := c.clientsFor(as)
	if err != nil {
		return actions.Result{}, err
	}
	return actions.Run(ctx, cl.Dynamic, req, time.Now())
}

// exclusive runs fn unless another apply or rollback is running.
func (c *uiCluster) exclusive(ctx context.Context, fn func(context.Context) error) error {
	if !c.busy.TryLock() {
		return server.ErrBusy
	}
	defer c.busy.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), applyTimeout)
	defer cancel()
	return fn(ctx)
}

func (c *uiCluster) Apply(ctx context.Context, as rest.ImpersonationConfig) (server.ApplyResult, error) {
	var res server.ApplyResult
	err := c.exclusive(ctx, func(ctx context.Context) error {
		cl, err := c.clientsFor(as)
		if err != nil {
			return err
		}
		h, err := newHelmAs(c.kubeconfig, c.cacheDir, as)
		if err != nil {
			return err
		}
		s, err := c.loadStack(ctx, cl)
		if err != nil {
			return err
		}
		var log bytes.Buffer
		objs := apply.Objects{Dynamic: cl.Dynamic, Mapper: cl.Mapper}
		res.Outcomes, err = apply.Apply(ctx, h, s, apply.Options{Out: &log, Objects: &objs, Getenv: c.getenv()})
		res.Log = log.String()
		return err
	})
	return res, err
}

func (c *uiCluster) History(ctx context.Context, as rest.ImpersonationConfig, id string) ([]apply.Revision, error) {
	cl, err := c.clientsFor(as)
	if err != nil {
		return nil, err
	}
	s, err := c.loadStack(ctx, cl)
	if err != nil {
		return nil, err
	}
	h, err := newHelmAs(c.kubeconfig, c.cacheDir, as)
	if err != nil {
		return nil, err
	}
	return apply.History(h, s, id)
}

func (c *uiCluster) Rollback(ctx context.Context, as rest.ImpersonationConfig, id string, to int) (apply.RollbackResult, error) {
	var res apply.RollbackResult
	err := c.exclusive(ctx, func(ctx context.Context) error {
		cl, err := c.clientsFor(as)
		if err != nil {
			return err
		}
		s, err := c.loadStack(ctx, cl)
		if err != nil {
			return err
		}
		h, err := newHelmAs(c.kubeconfig, c.cacheDir, as)
		if err != nil {
			return err
		}
		res, err = apply.Rollback(ctx, h, s, id, apply.RollbackOptions{To: to})
		return err
	})
	return res, err
}

// Graph subscribes to the identity's graph watch. The watch keeps running for
// a minute after the last tab closes, so a reload does not list everything
// again.
func (c *uiCluster) Graph(ctx context.Context, as rest.ImpersonationConfig) (<-chan graph.Update, error) {
	c.mu.Lock()
	if c.hub == nil {
		c.hub = &graph.Hub{Grace: time.Minute, Logger: c.log, Connect: func(as rest.ImpersonationConfig) (dynamic.Interface, error) {
			cl, err := c.clientsFor(as)
			return cl.Dynamic, err
		}}
	}
	hub := c.hub
	c.mu.Unlock()
	return hub.Subscribe(ctx, as)
}
