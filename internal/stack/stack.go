// Package stack reads and validates k8smatic stack files (apiVersion
// k8smatic/v1): the cluster settings for init and the Helm releases for
// apply.
package stack

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

// APIVersion and Kind identify a stack file.
const (
	APIVersion = "k8smatic/v1"
	Kind       = "Stack"
)

// Stack is a parsed stack file.
type Stack struct {
	APIVersion   string       `json:"apiVersion"`
	Kind         string       `json:"kind"`
	Metadata     Metadata     `json:"metadata"`
	Cluster      *Cluster     `json:"cluster,omitempty"`
	Repositories []Repository `json:"repositories,omitempty"`
	Releases     []Release    `json:"releases,omitempty"`

	// Dir is the directory of the stack file; relative paths resolve from it.
	Dir string `json:"-"`
}

// Metadata names the stack; the name is also the cluster name.
type Metadata struct {
	Name string `json:"name"`
}

// Cluster holds the settings used by `k8smatic init -f`.
type Cluster struct {
	Host        string   `json:"host"`
	K3sVersion  string   `json:"k3sVersion,omitempty"`
	UpstreamDNS []string `json:"upstreamDNS,omitempty"`
	TLSSANs     []string `json:"tlsSANs,omitempty"`
}

// Repository is a classic (HTTP) Helm chart repository.
type Repository struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Release is one Helm release.
type Release struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	// Chart is "<repository>/<chart>", "oci://..." or a local path starting
	// with "./", "../" or "/".
	Chart       string         `json:"chart"`
	Version     string         `json:"version"`
	Values      map[string]any `json:"values,omitempty"`
	ValuesFiles []string       `json:"valuesFiles,omitempty"`
	Set         []Set          `json:"set,omitempty"`
	// Needs lists releases ("namespace/name") installed before this one.
	Needs           []string `json:"needs,omitempty"`
	CreateNamespace *bool    `json:"createNamespace,omitempty"`
	Wait            *bool    `json:"wait,omitempty"`
	Timeout         string   `json:"timeout,omitempty"`
	// Adopt lets apply take over a release that exists but was not created
	// by this stack.
	Adopt bool `json:"adopt,omitempty"`
}

// Set assigns one value by path, from exactly one source.
type Set struct {
	Name  string `json:"name"`
	Value any    `json:"value,omitempty"`
	Env   string `json:"env,omitempty"`
	File  string `json:"file,omitempty"`
}

// DefaultTimeout bounds each release when wait is on.
const DefaultTimeout = 5 * time.Minute

// ID is the release's unique key, "namespace/name".
func (r Release) ID() string { return r.Namespace + "/" + r.Name }

// ShouldCreateNamespace defaults to true.
func (r Release) ShouldCreateNamespace() bool { return r.CreateNamespace == nil || *r.CreateNamespace }

// ShouldWait defaults to true.
func (r Release) ShouldWait() bool { return r.Wait == nil || *r.Wait }

// TimeoutDuration returns the release timeout (validated by Load).
func (r Release) TimeoutDuration() time.Duration {
	if r.Timeout == "" {
		return DefaultTimeout
	}
	d, _ := time.ParseDuration(r.Timeout)
	return d
}

// ChartKind classifies Release.Chart.
type ChartKind int

const (
	RepoChart ChartKind = iota
	OCIChart
	LocalChart
)

// Kind returns how the chart is located.
func (r Release) ChartKind() ChartKind {
	switch {
	case strings.HasPrefix(r.Chart, "oci://"):
		return OCIChart
	case strings.HasPrefix(r.Chart, "./"), strings.HasPrefix(r.Chart, "../"), strings.HasPrefix(r.Chart, "/"):
		return LocalChart
	default:
		return RepoChart
	}
}

// Load reads, strictly parses and validates a stack file.
func Load(path string) (*Stack, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	s.Dir = filepath.Dir(abs)
	return s, nil
}

// Parse strictly parses and validates a stack document. Unknown fields are
// errors, so typos never pass silently.
func Parse(data []byte) (*Stack, error) {
	var s Stack
	if err := yaml.UnmarshalStrict(data, &s); err != nil {
		return nil, err
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return &s, nil
}

var (
	// NameRE is a DNS-1123 label: stack, repository and namespace names.
	NameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	// releaseNameRE is Helm's release name rule (at most 53 characters).
	releaseNameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)
	// exactVersionRE accepts only full versions: no ranges, wildcards or
	// partial versions, so an apply is reproducible.
	exactVersionRE = regexp.MustCompile(`^v?\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
	envNameRE      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// Validate checks the whole stack and reports every problem at once.
func (s *Stack) Validate() error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	if s.APIVersion != APIVersion {
		add("apiVersion must be %q, got %q", APIVersion, s.APIVersion)
	}
	if s.Kind != Kind {
		add("kind must be %q, got %q", Kind, s.Kind)
	}
	if !NameRE.MatchString(s.Metadata.Name) {
		add("metadata.name %q must be a DNS label (lowercase letters, digits, dashes)", s.Metadata.Name)
	}
	if c := s.Cluster; c != nil && c.Host == "" {
		add("cluster.host is required when cluster is set")
	}

	repos := map[string]bool{}
	for i, r := range s.Repositories {
		at := fmt.Sprintf("repositories[%d]", i)
		if !NameRE.MatchString(r.Name) {
			add("%s.name %q must be a DNS label", at, r.Name)
		}
		if repos[r.Name] {
			add("%s: repository %q is defined twice", at, r.Name)
		}
		repos[r.Name] = true
		if u, err := url.Parse(r.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			add("%s.url %q must be an http(s) URL", at, r.URL)
		}
	}

	ids := map[string]bool{}
	for _, r := range s.Releases {
		ids[r.ID()] = true
	}
	seen := map[string]bool{}
	for i, r := range s.Releases {
		at := fmt.Sprintf("releases[%d] (%s)", i, r.Name)
		if len(r.Name) > 53 || !releaseNameRE.MatchString(r.Name) {
			add("%s: name must be a lowercase DNS name of at most 53 characters", at)
		}
		if !NameRE.MatchString(r.Namespace) {
			add("%s: namespace %q must be a DNS label", at, r.Namespace)
		}
		if seen[r.ID()] {
			add("%s: release %s is defined twice", at, r.ID())
		}
		seen[r.ID()] = true
		switch r.ChartKind() {
		case RepoChart:
			repo, chart, ok := strings.Cut(r.Chart, "/")
			if !ok || chart == "" || strings.Contains(chart, "/") {
				add("%s: chart %q must be <repository>/<chart>, oci://... or a local path (./...)", at, r.Chart)
			} else if !repos[repo] {
				add("%s: chart %q uses repository %q, which is not defined", at, r.Chart, repo)
			}
		case OCIChart:
			if strings.Contains(strings.TrimPrefix(r.Chart, "oci://"), ":") {
				add("%s: put the version in version, not in the OCI reference %q", at, r.Chart)
			}
		}
		if !exactVersionRE.MatchString(r.Version) {
			add("%s: version %q must be an exact version like 1.2.3 (no ranges)", at, r.Version)
		}
		if r.Timeout != "" {
			if d, err := time.ParseDuration(r.Timeout); err != nil || d <= 0 {
				add("%s: timeout %q must be a positive duration like 5m", at, r.Timeout)
			}
		}
		for j, set := range r.Set {
			sources := 0
			for _, has := range []bool{set.Value != nil, set.Env != "", set.File != ""} {
				if has {
					sources++
				}
			}
			if set.Name == "" || strings.HasPrefix(set.Name, ".") || strings.HasSuffix(set.Name, ".") || strings.Contains(set.Name, "..") {
				add("%s: set[%d].name %q must be a dotted path like a.b.c", at, j, set.Name)
			}
			if sources != 1 {
				add("%s: set[%d] (%s) needs exactly one of value, env or file", at, j, set.Name)
			}
			if set.Env != "" && !envNameRE.MatchString(set.Env) {
				add("%s: set[%d].env %q is not a valid variable name", at, j, set.Env)
			}
		}
		for _, n := range r.Needs {
			switch {
			case !strings.Contains(n, "/"):
				add("%s: needs %q must be namespace/name", at, n)
			case n == r.ID():
				add("%s: a release cannot need itself", at)
			case !ids[n]:
				add("%s: needs %q, which is not a release in this stack", at, n)
			}
		}
	}
	if len(errs) == 0 {
		if _, err := s.Order(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Order returns the releases in install order: file order, moved only as far
// as needed so every release comes after the ones it needs.
func (s *Stack) Order() ([]Release, error) {
	index := map[string]int{}
	for i, r := range s.Releases {
		index[r.ID()] = i
	}
	done := make([]bool, len(s.Releases))
	var out []Release
	for len(out) < len(s.Releases) {
		progress := false
		for i, r := range s.Releases {
			if done[i] {
				continue
			}
			ready := true
			for _, n := range r.Needs {
				if j, ok := index[n]; ok && !done[j] {
					ready = false
					break
				}
			}
			if ready {
				done[i] = true
				out = append(out, r)
				progress = true
				break // restart from the top to keep file order
			}
		}
		if !progress {
			var stuck []string
			for i, r := range s.Releases {
				if !done[i] {
					stuck = append(stuck, r.ID())
				}
			}
			return nil, fmt.Errorf("dependency cycle between releases: %s", strings.Join(stuck, ", "))
		}
	}
	return out, nil
}

// Path resolves a path from the stack file: relative to its directory, with
// a leading "~/" expanded to the home directory.
func (s *Stack) Path(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, strings.TrimPrefix(p, "~")), nil
	}
	if filepath.IsAbs(p) {
		return p, nil
	}
	return filepath.Join(s.Dir, p), nil
}

// RepositoryURL returns the URL of a repository by name.
func (s *Stack) RepositoryURL(name string) (string, bool) {
	for _, r := range s.Repositories {
		if r.Name == name {
			return r.URL, true
		}
	}
	return "", false
}

// ValidateInCluster checks what a stack kept in the cluster (edited from the
// in-cluster UI) may not do, on top of Validate: it is applied by a server
// pod, so it must not read that pod's files or environment (its service
// account token lives there). Charts come from repositories or OCI
// registries, values are inline. reserved lists stack names in use by
// k8smatic itself.
func (s *Stack) ValidateInCluster(reserved ...string) error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	for _, name := range reserved {
		if s.Metadata.Name == name {
			add("metadata.name %q is reserved for k8smatic's own releases: pick another name", name)
		}
	}
	for i, r := range s.Releases {
		at := fmt.Sprintf("releases[%d] (%s)", i, r.ID())
		if r.ChartKind() == LocalChart {
			add("%s.chart: local charts are not available in the cluster: use a repository or an oci:// chart", at)
		}
		if len(r.ValuesFiles) > 0 {
			add("%s.valuesFiles: not available in the cluster: put the values inline", at)
		}
		for j, set := range r.Set {
			if set.Env != "" || set.File != "" {
				add("%s.set[%d]: env and file are not available in the cluster: use value", at, j)
			}
		}
	}
	return errors.Join(errs...)
}
