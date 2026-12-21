package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"helm.sh/helm/v4/pkg/action"
	helmkube "helm.sh/helm/v4/pkg/kube"
	"helm.sh/helm/v4/pkg/storage/driver"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/jgermade/k8smatic/internal/apply"
	"github.com/jgermade/k8smatic/internal/auth"
	"github.com/jgermade/k8smatic/internal/bootstrap"
	"github.com/jgermade/k8smatic/internal/install"
	"github.com/jgermade/k8smatic/internal/server"
	"github.com/jgermade/k8smatic/internal/version"
)

// Replaced in tests.
var (
	kubeFor = func(kubeconfig string) (kubernetes.Interface, error) {
		cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
		if err != nil {
			return nil, err
		}
		return kubernetes.NewForConfig(cfg)
	}
	lookupHost = net.DefaultResolver.LookupHost
	localAddrs = net.InterfaceAddrs
)

// clusterFlags are the flags shared by install and uninstall to find the
// cluster.
func clusterFlags(fs *flag.FlagSet) (name, kubeconfig *string) {
	name = fs.String("name", "local", "cluster name (k8smatic init --local uses \"local\")")
	kubeconfig = fs.String("kubeconfig", "", "kubeconfig (default: the one k8smatic init saved for the cluster)")
	return
}

func resolveKubeconfig(name, kubeconfig string) (string, error) {
	if kubeconfig == "" {
		var err error
		if kubeconfig, err = kubeconfigFor(name); err != nil {
			return "", err
		}
	}
	if _, err := os.Stat(kubeconfig); errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("no kubeconfig at %s: run k8smatic init or pass --kubeconfig", kubeconfig)
	}
	return kubeconfig, nil
}

func runInstall(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(stderr)
	name, kubeconfig := clusterFlags(fs)
	domain := fs.String("domain", "", "serve the UI at https://<domain> with a Let's Encrypt certificate (default: the previous install's; none means SSH tunnel)")
	email := fs.String("acme-email", "", "email for the Let's Encrypt account (required with --domain)")
	noDomain := fs.Bool("no-domain", false, "drop the domain of a previous install and use the SSH tunnel")
	image := fs.String("image", "", "k8smatic image (default: "+install.Image+":<this version>)")
	tlsSecret := fs.String("tls-secret", "", "serve the domain with this existing kubernetes.io/tls Secret of the "+install.Namespace+" namespace")
	tlsIssuer := fs.String("tls-issuer", "", "get the domain's certificate from this existing cert-manager ClusterIssuer")
	tlsResolver := fs.String("tls-certresolver", "", "let Traefik get the domain's certificate with this ACME certificate resolver")
	tlsLE := fs.Bool("tls-letsencrypt", false, "use k8smatic's own Let's Encrypt issuer (the default; drops a previous --tls-* choice)")
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: k8smatic install [flags]\n\n"+
			"Deploys the k8smatic web UI into the cluster, or updates it. With a domain it is\n"+
			"served over HTTPS behind the cluster's ingress (Traefik and cert-manager are\n"+
			"installed only if missing); without one it is reached through an SSH tunnel.\n"+
			"The certificate comes from Let's Encrypt through cert-manager, unless one of the\n"+
			"--tls-* flags names a source the cluster already has.\n"+
			"Prints a one-time setup link while no owner exists.\n\nFlags:\n")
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
	fail := func(err error) int { fmt.Fprintf(stderr, "error: %v\n", err); return 1 }

	path, err := resolveKubeconfig(*name, *kubeconfig)
	if err != nil {
		return fail(err)
	}
	kube, err := kubeFor(path)
	if err != nil {
		return fail(err)
	}
	prev, installed, err := install.LoadRecord(ctx, kube)
	if err != nil {
		return fail(fmt.Errorf("reading the install record: %w", err))
	}

	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	opts := install.Options{Domain: *domain, ACMEEmail: *email, Image: *image, TunnelPort: tunnelPort}
	if installed && !set["domain"] && !*noDomain {
		opts.Domain = prev.Domain
	}
	if installed && !set["acme-email"] && opts.Domain == prev.Domain {
		opts.ACMEEmail = prev.ACMEEmail
	}
	if *noDomain {
		opts.Domain, opts.ACMEEmail = "", ""
	}
	opts.Domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(opts.Domain), "."))
	if opts.Domain != "" && (strings.ContainsAny(opts.Domain, "/:@ ") || !strings.Contains(opts.Domain, ".")) {
		fmt.Fprintf(stderr, "error: invalid domain %q\n", opts.Domain)
		return 2
	}
	tlsChoice := install.TLS{Secret: strings.TrimSpace(*tlsSecret), Issuer: strings.TrimSpace(*tlsIssuer), CertResolver: strings.TrimSpace(*tlsResolver)}
	switch {
	case *tlsLE && !tlsChoice.IsZero():
		fmt.Fprintln(stderr, "error: --tls-letsencrypt goes alone, without another --tls-* flag")
		return 2
	case !tlsChoice.IsZero() || *tlsLE:
		opts.TLS = tlsChoice
	case installed && opts.Domain != "" && opts.Domain == prev.Domain:
		opts.TLS = prev.TLS // the same domain keeps its certificate source
	}
	if opts.Image == "" {
		if version.Version == "dev" {
			fmt.Fprintln(stderr, "error: this is a development build: pass --image")
			return 2
		}
		opts.Image = install.Image + ":" + version.Version
	}
	if opts.Domain != "" {
		warnDNS(ctx, stdout, opts.Domain)
	}

	found, err := install.Detect(ctx, kube)
	if err != nil {
		return fail(err)
	}
	if opts.TLS.Secret != "" {
		if err := checkTLSSecret(ctx, kube, opts.TLS.Secret); err != nil {
			return fail(err)
		}
	}
	dir, err := os.MkdirTemp("", "k8smatic-install-")
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(dir)
	s, rec, err := install.Plan(opts, found, prev, dir)
	if err != nil {
		return fail(err)
	}
	if opts.Domain != "" {
		if found.IngressClass != "" {
			fmt.Fprintf(stdout, "Using the cluster's ingress class %q.\n", found.IngressClass)
		}
		if found.CertManager && (opts.TLS.IsZero() || opts.TLS.Issuer != "") {
			fmt.Fprintln(stdout, "Using the cluster's cert-manager.")
		}
		fmt.Fprintf(stdout, "Certificate: %s.\n", opts.TLS.Describe())
	}

	if _, err := kube.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: install.Namespace, Labels: map[string]string{"app.kubernetes.io/managed-by": "k8smatic"},
	}}, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		return fail(err)
	}
	cache, err := cacheDir()
	if err != nil {
		return fail(err)
	}
	h, err := newHelm(path, cache)
	if err != nil {
		return fail(err)
	}
	if _, err := apply.Apply(ctx, h, s, apply.Options{Out: stdout}); err != nil {
		if strings.HasPrefix(err.Error(), install.Namespace+"/"+install.ReleaseName+":") {
			err = fmt.Errorf("%w\nSee why with `kubectl -n %s get pods` and `kubectl -n %s describe pod`: "+
				"the image %s must be pullable from the cluster", err, install.Namespace, install.Namespace, opts.Image)
		}
		return fail(err)
	}
	if err := install.SaveRecord(ctx, kube, rec); err != nil {
		return fail(fmt.Errorf("saving the install record: %w", err))
	}
	if _, err := server.EnsureBindings(ctx, kube); err != nil {
		return fail(err)
	}

	fmt.Fprintf(stdout, "\nk8smatic %s is deployed in namespace %s.\n", opts.Image, install.Namespace)
	base := opts.BaseURL()
	if opts.Domain == "" {
		svc, err := kube.CoreV1().Services(install.Namespace).Get(ctx, install.ReleaseName, metav1.GetOptions{})
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "There is no domain: from your computer, open a tunnel to this server\n\n"+
			"    ssh -N -L %s:%s:80 <user>@<this server>\n\nand browse %s\n", tunnelPort, svc.Spec.ClusterIP, base)
	} else {
		if opts.TLS.Secret != "" {
			fmt.Fprintf(stdout, "Browse %s\n", base)
		} else {
			fmt.Fprintf(stdout, "Browse %s (the certificate can take a minute to be issued).\n", base)
		}
	}

	// Setup link while there is no owner. Only the hash goes to the cluster.
	state, err := (&auth.SecretStore{Client: kube, Namespace: install.Namespace, Name: authSecretName}).Load(ctx)
	if err != nil {
		return fail(err)
	}
	for _, u := range state.Users {
		if u.Role == auth.Owner {
			return 0
		}
	}
	token := auth.NewSetupTokenValue()
	sec := auth.SetupSecret(install.Namespace, setupSecretName, token, time.Now().Add(auth.SetupTokenTTL))
	if _, err := kube.CoreV1().Secrets(install.Namespace).Update(ctx, sec, metav1.UpdateOptions{}); apierrors.IsNotFound(err) {
		_, err = kube.CoreV1().Secrets(install.Namespace).Create(ctx, sec, metav1.CreateOptions{})
		if err != nil {
			return fail(err)
		}
	} else if err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "\nNo owner yet. Open this link within %v to set up the first owner and the mail server\n"+
		"(run `k8smatic install` again for a new one):\n\n    %s/#setup=%s\n\n", auth.SetupTokenTTL, base, token)
	return 0
}

// checkTLSSecret fails unless the Secret exists in k8smatic's namespace and
// holds a certificate: the ingress can only use Secrets of its own namespace.
func checkTLSSecret(ctx context.Context, kube kubernetes.Interface, name string) error {
	sec, err := kube.CoreV1().Secrets(install.Namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return fmt.Errorf("there is no Secret %s in namespace %s: the ingress can only use a Secret of its own namespace.\n"+
			"Create it first, e.g. kubectl create namespace %s; kubectl -n %s create secret tls %s --cert=tls.crt --key=tls.key",
			name, install.Namespace, install.Namespace, install.Namespace, name)
	}
	if err != nil {
		return fmt.Errorf("reading Secret %s/%s: %w", install.Namespace, name, err)
	}
	if sec.Type != corev1.SecretTypeTLS || len(sec.Data[corev1.TLSCertKey]) == 0 || len(sec.Data[corev1.TLSPrivateKeyKey]) == 0 {
		return fmt.Errorf("the Secret %s/%s is not a kubernetes.io/tls Secret with tls.crt and tls.key", install.Namespace, name)
	}
	return nil
}

// warnDNS says when the domain does not resolve to an address of this
// machine; Let's Encrypt needs it to reach the server on port 80. Behind NAT
// the public address is not local, so this only warns.
func warnDNS(ctx context.Context, out io.Writer, domain string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := lookupHost(ctx, domain)
	if err != nil || len(addrs) == 0 {
		fmt.Fprintf(out, "Warning: %s does not resolve yet: point it to this server, or the certificate will not be issued.\n", domain)
		return
	}
	local, _ := localAddrs()
	for _, a := range local {
		ip, _, _ := net.ParseCIDR(a.String())
		for _, r := range addrs {
			if ip != nil && ip.Equal(net.ParseIP(r)) {
				return
			}
		}
	}
	fmt.Fprintf(out, "Warning: %s resolves to %s, not to an address of this machine. That is fine behind NAT;\n"+
		"otherwise the certificate will not be issued until it points here.\n", domain, strings.Join(addrs, ", "))
}

func runUninstall(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	fs.SetOutput(stderr)
	name, kubeconfig := clusterFlags(fs)
	keepData := fs.Bool("keep-data", false, "keep the k8smatic namespace with its users and settings")
	local := fs.Bool("local", false, "also undo init --local on this machine: an adopted k3s gets its original settings back")
	removeK3s := fs.Bool("remove-k3s", false, "with --local, remove a k3s that k8smatic installed, with all its data")
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: k8smatic uninstall [flags]\n\n"+
			"Removes the in-cluster k8smatic: its release, the Traefik and cert-manager it\n"+
			"installed (never ones the cluster already had), the web users' bindings and,\n"+
			"unless --keep-data, its namespace with users and settings.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || *removeK3s && !*local {
		fs.Usage()
		return 2
	}
	fail := func(err error) int { fmt.Fprintf(stderr, "error: %v\n", err); return 1 }

	path, err := resolveKubeconfig(*name, *kubeconfig)
	if err != nil && !*local {
		return fail(err)
	}
	if err == nil {
		if code := uninstallFromCluster(ctx, path, *keepData, stdout, stderr); code != 0 {
			return code
		}
	}
	if *local {
		done, err := bootstrap.Uninstall(ctx, localRunner(), bootstrap.UninstallOptions{RemoveK3s: *removeK3s, Out: stdout})
		if err != nil {
			return fail(err)
		}
		if *removeK3s && len(done) > 0 && path != "" {
			_ = os.Remove(path)
		}
	}
	fmt.Fprintln(stdout, "k8smatic is uninstalled.")
	return 0
}

func uninstallFromCluster(ctx context.Context, path string, keepData bool, stdout, stderr io.Writer) int {
	fail := func(err error) int { fmt.Fprintf(stderr, "error: %v\n", err); return 1 }
	kube, err := kubeFor(path)
	if err != nil {
		return fail(err)
	}
	rec, _, err := install.LoadRecord(ctx, kube)
	if err != nil {
		return fail(err)
	}
	cache, err := cacheDir()
	if err != nil {
		return fail(err)
	}
	h, err := newHelm(path, cache)
	if err != nil {
		return fail(err)
	}
	releases := []string{install.Namespace + "/" + install.ReleaseName}
	for i := len(rec.Managed) - 1; i >= 0; i-- {
		releases = append(releases, rec.Managed[i])
	}
	for _, id := range releases {
		ns, rel, _ := strings.Cut(id, "/")
		cfg, err := h.Config(ns)
		if err != nil {
			return fail(err)
		}
		un := action.NewUninstall(cfg)
		un.WaitStrategy = helmkube.HookOnlyStrategy
		if _, err := un.Run(rel); err != nil && !errors.Is(err, driver.ErrReleaseNotFound) {
			return fail(fmt.Errorf("uninstalling %s: %w", id, err))
		}
		fmt.Fprintf(stdout, "→ uninstall %s\n", id)
	}
	for _, crb := range []string{server.GroupOwners, server.GroupAdmins} {
		if err := kube.RbacV1().ClusterRoleBindings().Delete(ctx, crb, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return fail(err)
		}
	}
	if keepData {
		if err := kube.CoreV1().ConfigMaps(install.Namespace).Delete(ctx, install.RecordName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return fail(err)
		}
		fmt.Fprintf(stdout, "Kept namespace %s with the users and settings.\n", install.Namespace)
		return 0
	}
	if err := kube.CoreV1().Namespaces().Delete(ctx, install.Namespace, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fail(err)
	}
	fmt.Fprintf(stdout, "→ delete namespace %s\n", install.Namespace)
	return 0
}
