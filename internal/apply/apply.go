// Package apply installs and upgrades the releases of a stack with the Helm
// SDK.
//
// Apply is idempotent: each release managed by k8smatic carries a label with
// a digest of its chart and computed values, and a release whose digest has
// not changed is left alone instead of getting a new revision. Releases are
// never deleted unless pruning is requested.
package apply

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/Masterminds/semver/v3"
	"helm.sh/helm/v4/pkg/action"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/cli"
	"helm.sh/helm/v4/pkg/kube"
	"helm.sh/helm/v4/pkg/registry"
	ri "helm.sh/helm/v4/pkg/release"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"

	"github.com/jgermade/k8smatic/internal/stack"
)

// Labels set on every release k8smatic manages.
const (
	StackLabel  = "k8smatic.dev/stack"
	DigestLabel = "k8smatic.dev/digest"
)

// Helm provides what Apply needs from Helm; NewHelm builds the real one.
type Helm struct {
	// Config returns an action configuration bound to a namespace ("" for
	// all namespaces).
	Config func(namespace string) (*action.Configuration, error)
	// Settings locate chart caches; RegistryClient pulls OCI charts.
	Settings       *cli.EnvSettings
	RegistryClient *registry.Client
}

// Options configures Apply.
type Options struct {
	// Prune uninstalls releases of this stack that are no longer in the file.
	Prune bool
	// Getenv resolves set entries with env; default os.LookupEnv.
	Getenv func(string) (string, bool)
	Out    io.Writer
	// Objects, when set, lets Apply check releases whose stack did not change
	// for drift and repair it. Without it they are skipped as unchanged.
	Objects *Objects
}

// Action is what happened to a release.
type Action string

const (
	Installed Action = "installed"
	Upgraded  Action = "upgraded"
	Unchanged Action = "unchanged"
	// Repaired: the stack did not change but objects had drifted from it
	// (edited by hand or by another tool), so it was applied again.
	Repaired    Action = "repaired"
	Orphaned    Action = "orphaned"
	Uninstalled Action = "uninstalled"
)

// Outcome is the result for one release.
type Outcome struct {
	ID       string `json:"id"` // namespace/name
	Action   Action `json:"action"`
	Revision int    `json:"revision,omitempty"`
	// Reason says why a release was skipped.
	Reason string `json:"reason,omitempty"`
}

// Apply brings the cluster in line with the stack. It stops at the first
// release that fails; releases already applied stay applied.
func Apply(ctx context.Context, h Helm, s *stack.Stack, opts Options) ([]Outcome, error) {
	if opts.Getenv == nil {
		opts.Getenv = os.LookupEnv
	}
	if opts.Out == nil {
		opts.Out = io.Discard
	}
	releases, err := s.Order()
	if err != nil {
		return nil, err
	}
	// Resolve every release's values first, so a missing variable or file
	// stops the apply before anything changes.
	values := map[string]map[string]any{}
	var errs []error
	for _, r := range releases {
		v, err := s.Values(r, opts.Getenv)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.ID(), err))
		}
		values[r.ID()] = v
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	skipped, err := skips(h, s, releases)
	if err != nil {
		return nil, err
	}
	var outcomes []Outcome
	for _, r := range releases {
		if why, ok := skipped[r.ID()]; ok {
			o := Outcome{ID: r.ID(), Action: Skipped, Reason: why}
			fmt.Fprintf(opts.Out, "%-40s skipped: %s\n", o.ID, why)
			outcomes = append(outcomes, o)
			continue
		}
		o, err := applyRelease(ctx, h, opts.Objects, s, r, values[r.ID()])
		if err != nil {
			return outcomes, fmt.Errorf("%s: %w", r.ID(), err)
		}
		fmt.Fprintf(opts.Out, "%-40s %s%s\n", o.ID, o.Action, revision(o))
		outcomes = append(outcomes, o)
	}

	orphans, err := orphans(h, s)
	if err != nil {
		return outcomes, err
	}
	for _, rel := range orphans {
		o := Outcome{ID: rel.Namespace + "/" + rel.Name, Action: Orphaned, Revision: rel.Version}
		if opts.Prune {
			cfg, err := h.Config(rel.Namespace)
			if err != nil {
				return outcomes, err
			}
			un := action.NewUninstall(cfg)
			un.WaitStrategy = kube.HookOnlyStrategy
			if _, err := un.Run(rel.Name); err != nil {
				return outcomes, fmt.Errorf("%s: uninstall: %w", o.ID, err)
			}
			o.Action = Uninstalled
			fmt.Fprintf(opts.Out, "%-40s uninstalled\n", o.ID)
		} else {
			fmt.Fprintf(opts.Out, "%-40s orphaned: no longer in the stack file (remove with --prune)\n", o.ID)
		}
		outcomes = append(outcomes, o)
	}
	return outcomes, nil
}

func revision(o Outcome) string {
	if o.Revision == 0 {
		return ""
	}
	return fmt.Sprintf(" (revision %d)", o.Revision)
}

func applyRelease(ctx context.Context, h Helm, objs *Objects, s *stack.Stack, r stack.Release, values map[string]any) (Outcome, error) {
	out := Outcome{ID: r.ID()}
	cfg, err := h.Config(r.Namespace)
	if err != nil {
		return out, err
	}
	ch, err := loadChart(h, cfg, s, r)
	if err != nil {
		return out, err
	}
	digest, err := Digest(ch, values)
	if err != nil {
		return out, err
	}
	labels := map[string]string{StackLabel: s.Metadata.Name, DigestLabel: digest}

	current, deployed, err := history(cfg, r.Name)
	if err != nil {
		return out, err
	}
	if current != nil && current.Labels[StackLabel] != s.Metadata.Name && !r.Adopt {
		owner := current.Labels[StackLabel]
		if owner == "" {
			owner = "no k8smatic stack"
		} else {
			owner = "stack " + owner
		}
		return out, fmt.Errorf("release exists and belongs to %s: set adopt: true to take it over", owner)
	}

	wait := kube.HookOnlyStrategy
	if r.ShouldWait() {
		wait = kube.StatusWatcherStrategy
	}

	if current != nil && current.Info != nil && current.Info.Status == rcommon.StatusDeployed &&
		current.Labels[DigestLabel] == digest && current.Labels[StackLabel] == s.Metadata.Name {
		out.Action, out.Revision = Unchanged, current.Version
		if objs == nil {
			return out, nil
		}
		// Same stack, but the objects may have been changed behind its back:
		// apply again only if diff finds something to undo.
		d, err := diffRelease(ctx, h, *objs, s, r, values)
		if err != nil {
			return out, fmt.Errorf("check drift: %w", err)
		}
		if len(d.Changes) == 0 {
			return out, nil
		}
	}
	repair := out.Action == Unchanged

	var rel ri.Releaser
	if current == nil || !deployed {
		// New release, or one whose only revisions failed: install, replacing
		// the failed record if there is one.
		in := action.NewInstall(cfg)
		in.ReleaseName = r.Name
		in.Namespace = r.Namespace
		in.CreateNamespace = r.ShouldCreateNamespace()
		in.Replace = current != nil
		in.ServerSideApply = true
		in.WaitStrategy = wait
		in.Timeout = r.TimeoutDuration()
		in.Labels = labels
		in.TakeOwnership = r.Adopt
		// The stack is the source of truth: take over fields other managers
		// set, as diff's dry run assumes.
		in.ForceConflicts = true
		rel, err = in.RunWithContext(ctx, ch, values)
		out.Action = Installed
	} else {
		up := action.NewUpgrade(cfg)
		up.Namespace = r.Namespace
		up.ServerSideApply = "auto"
		up.WaitStrategy = wait
		up.Timeout = r.TimeoutDuration()
		up.Labels = labels
		up.TakeOwnership = r.Adopt
		// Only valid with server-side apply; a client-side release gets a
		// three-way merge, which overwrites drifted fields anyway.
		up.ForceConflicts = current.ApplyMethod == string(release.ApplyMethodServerSideApply)
		rel, err = up.RunWithContext(ctx, r.Name, ch, values)
		out.Action = Upgraded
		if repair {
			out.Action = Repaired
		}
	}
	if err != nil {
		return out, err
	}
	if v1, ok := rel.(*release.Release); ok {
		out.Revision = v1.Version
	}
	return out, nil
}

// history returns the latest revision of a release (nil if it does not
// exist or was uninstalled) and whether any revision was ever deployed.
func history(cfg *action.Configuration, name string) (*release.Release, bool, error) {
	revs, err := cfg.Releases.History(name)
	if errors.Is(err, driver.ErrReleaseNotFound) || (err == nil && len(revs) == 0) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var all []*release.Release
	for _, r := range revs {
		if v1, ok := r.(*release.Release); ok {
			all = append(all, v1)
		}
	}
	if len(all) == 0 {
		return nil, false, nil
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Version < all[j].Version })
	latest := all[len(all)-1]
	if latest.Info != nil && latest.Info.Status == rcommon.StatusUninstalled {
		return nil, false, nil
	}
	deployed := false
	for _, r := range all {
		if r.Info != nil && (r.Info.Status == rcommon.StatusDeployed || r.Info.Status == rcommon.StatusSuperseded) {
			deployed = true
		}
	}
	return latest, deployed, nil
}

// loadChart locates (downloading when needed) and loads the chart, and checks
// that its version is exactly the one requested.
func loadChart(h Helm, cfg *action.Configuration, s *stack.Stack, r stack.Release) (*chart.Chart, error) {
	var path string
	switch r.ChartKind() {
	case stack.LocalChart:
		p, err := s.Path(r.Chart)
		if err != nil {
			return nil, err
		}
		path = p
	default:
		locate := action.NewInstall(cfg)
		locate.Version = r.Version
		locate.SetRegistryClient(h.RegistryClient)
		name := r.Chart
		if r.ChartKind() == stack.RepoChart {
			repo, chartName, _ := strings.Cut(r.Chart, "/")
			url, ok := s.RepositoryURL(repo)
			if !ok {
				return nil, fmt.Errorf("repository %q is not defined", repo)
			}
			locate.RepoURL = url
			name = chartName
		}
		p, err := locate.LocateChart(name, h.Settings)
		if err != nil {
			return nil, fmt.Errorf("locating chart %s %s: %w", r.Chart, r.Version, err)
		}
		path = p
	}
	ch, err := loader.Load(path)
	if err != nil {
		return nil, fmt.Errorf("loading chart %s: %w", r.Chart, err)
	}
	if ch.Metadata == nil || !sameVersion(ch.Metadata.Version, r.Version) {
		got := ""
		if ch.Metadata != nil {
			got = ch.Metadata.Version
		}
		return nil, fmt.Errorf("chart %s has version %q, the stack asks for %q", r.Chart, got, r.Version)
	}
	return ch, nil
}

func sameVersion(a, b string) bool {
	va, err1 := semver.NewVersion(a)
	vb, err2 := semver.NewVersion(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	return va.Equal(vb) && va.Metadata() == vb.Metadata()
}

// Digest identifies a chart's content plus the values it is installed with.
// It is truncated to fit in a label value (63 characters).
func Digest(ch *chart.Chart, values map[string]any) (string, error) {
	h := sha256.New()
	write := func(parts ...string) {
		for _, p := range parts {
			fmt.Fprintf(h, "%d:%s", len(p), p)
		}
	}
	write("k8smatic-digest-v1")
	var walk func(c *chart.Chart)
	walk = func(c *chart.Chart) {
		write("chart", c.Name(), c.Metadata.Version)
		files := map[string][]byte{}
		for _, f := range c.Raw {
			files[f.Name] = f.Data
		}
		names := make([]string, 0, len(files))
		for n := range files {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			write(n, string(files[n]))
		}
		for _, dep := range c.Dependencies() {
			walk(dep)
		}
	}
	walk(ch)
	vals, err := json.Marshal(values) // map keys are sorted
	if err != nil {
		return "", err
	}
	write("values", string(vals))
	return hex.EncodeToString(h.Sum(nil))[:40], nil
}

// orphans lists deployed releases labelled with this stack that the stack
// file no longer declares.
func orphans(h Helm, s *stack.Stack) ([]*release.Release, error) {
	cfg, err := h.Config("")
	if err != nil {
		return nil, err
	}
	list := action.NewList(cfg)
	list.AllNamespaces = true
	list.Selector = StackLabel + "=" + s.Metadata.Name
	list.StateMask = action.ListDeployed | action.ListFailed | action.ListPendingInstall | action.ListPendingUpgrade | action.ListPendingRollback
	found, err := list.Run()
	if err != nil {
		return nil, fmt.Errorf("listing releases: %w", err)
	}
	declared := map[string]bool{}
	for _, r := range s.Releases {
		declared[r.ID()] = true
	}
	var out []*release.Release
	for _, f := range found {
		rel, ok := f.(*release.Release)
		if !ok || declared[rel.Namespace+"/"+rel.Name] {
			continue
		}
		out = append(out, rel)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Namespace+"/"+out[i].Name < out[j].Namespace+"/"+out[j].Name
	})
	return out, nil
}
