package apply

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"helm.sh/helm/v4/pkg/action"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/kube"
	ri "helm.sh/helm/v4/pkg/release"
	release "helm.sh/helm/v4/pkg/release/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	"github.com/jgermade/k8smatic/internal/stack"
)

// FieldManager is the server-side apply field manager of everything k8smatic
// applies, so a diff dry-runs as the same manager the apply uses.
const FieldManager = "k8smatic"

func init() {
	// Helm otherwise uses the binary's base name, which changes with how it is
	// run (and is "apply.test" in tests).
	if kube.ManagedFieldsManager == "" {
		kube.ManagedFieldsManager = FieldManager
	}
}

// Objects reads and dry-runs objects in the cluster. status.Clients provides
// both.
type Objects struct {
	Dynamic dynamic.Interface
	Mapper  meta.RESTMapper
}

// ChangeAction is what applying would do to one object.
type ChangeAction string

const (
	Create ChangeAction = "create"
	Update ChangeAction = "update"
	Delete ChangeAction = "delete"
)

// ObjectChange is one object that applying would change.
type ObjectChange struct {
	Action    ChangeAction `json:"action"`
	Group     string       `json:"group"`
	Version   string       `json:"version"`
	Kind      string       `json:"kind"`
	Namespace string       `json:"namespace,omitempty"`
	Name      string       `json:"name"`
	// Diff is a unified diff of the object as YAML, live → after apply.
	// Secret values are never shown.
	Diff string `json:"diff"`
}

// ID is the object's graph node ID (group/Kind/namespace/name, "core" for
// the core group), so the UI can mark it on the graph.
func (c ObjectChange) ID() string {
	g := c.Group
	if g == "" {
		g = "core"
	}
	return g + "/" + c.Kind + "/" + c.Namespace + "/" + c.Name
}

// ReleaseDiff is what applying would do to one release.
type ReleaseDiff struct {
	ID string `json:"id"`
	// Install is true when the release does not exist yet.
	Install bool `json:"install"`
	// Orphan is true for a release of this stack no longer in the file
	// (only --prune would uninstall it).
	Orphan bool `json:"orphan,omitempty"`
	// Skipped says why apply would leave the release alone (the cluster
	// already runs that component); such a release has no changes.
	Skipped string         `json:"skipped,omitempty"`
	Changes []ObjectChange `json:"changes"`
	// Desired are the rendered objects, as apply would send them (Secret
	// values included: never serialize them).
	Desired []*unstructured.Unstructured `json:"-"`
}

// DiffOptions configures Diff.
type DiffOptions struct {
	// Getenv resolves set entries with env; default os.LookupEnv.
	Getenv func(string) (string, bool)
}

// dryRunApply asks the API server what an object would look like after a
// server-side apply, without changing it. Replaced in tests: the fake
// dynamic client has no server-side apply.
var dryRunApply = func(ctx context.Context, res dynamic.ResourceInterface, obj *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	return res.Apply(ctx, obj.GetName(), obj, metav1.ApplyOptions{
		FieldManager: FieldManager, Force: true, DryRun: []string{metav1.DryRunAll},
	})
}

// Diff reports, release by release, what Apply would change: objects to
// create, update (live state, including drift from manual edits, against the
// result of a server-side apply dry run) and delete. Nothing is changed.
func Diff(ctx context.Context, h Helm, objs Objects, s *stack.Stack, opts DiffOptions) ([]ReleaseDiff, error) {
	if opts.Getenv == nil {
		opts.Getenv = os.LookupEnv
	}
	releases, err := s.Order()
	if err != nil {
		return nil, err
	}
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
	var out []ReleaseDiff
	for _, r := range releases {
		if why, ok := skipped[r.ID()]; ok {
			out = append(out, ReleaseDiff{ID: r.ID(), Skipped: why, Changes: []ObjectChange{}})
			continue
		}
		d, err := diffRelease(ctx, h, objs, s, r, values[r.ID()])
		if err != nil {
			return out, fmt.Errorf("%s: %w", r.ID(), err)
		}
		out = append(out, d)
	}
	orphans, err := orphans(h, s)
	if err != nil {
		return out, err
	}
	for _, rel := range orphans {
		out = append(out, ReleaseDiff{ID: rel.Namespace + "/" + rel.Name, Orphan: true, Changes: []ObjectChange{}})
	}
	return out, nil
}

func diffRelease(ctx context.Context, h Helm, objs Objects, s *stack.Stack, r stack.Release, values map[string]any) (ReleaseDiff, error) {
	d := ReleaseDiff{ID: r.ID(), Changes: []ObjectChange{}}
	cfg, err := h.Config(r.Namespace)
	if err != nil {
		return d, err
	}
	ch, err := loadChart(h, cfg, s, r)
	if err != nil {
		return d, err
	}
	current, deployed, err := history(cfg, r.Name)
	if err != nil {
		return d, err
	}
	if current != nil && current.Labels[StackLabel] != s.Metadata.Name && !r.Adopt {
		return d, fmt.Errorf("release exists and does not belong to this stack: set adopt: true to take it over")
	}

	// Render exactly as apply would, as a dry run. "server" lets templates
	// use lookup against the cluster.
	d.Install = current == nil || !deployed
	rel, err := render(ctx, cfg, r, ch, values, d.Install, current != nil, action.DryRunServer)
	if err != nil && missingKind(err) {
		// The chart uses kinds the cluster does not serve yet, e.g. a
		// ClusterIssuer before the release that installs cert-manager's CRDs
		// has been applied. The server cannot build those objects, so render
		// them client-side, on a fresh configuration (a client dry run swaps
		// its Kubernetes client for a printer).
		if cfg, err = h.Config(r.Namespace); err != nil {
			return d, err
		}
		rel, err = render(ctx, cfg, r, ch, values, d.Install, current != nil, action.DryRunClient)
	}
	if err != nil {
		return d, fmt.Errorf("rendering: %w", err)
	}
	rendered, ok := rel.(*release.Release)
	if !ok {
		return d, errors.New("rendering: unexpected release type")
	}

	desired, err := parseManifest(rendered.Manifest, r.Namespace, objs.Mapper)
	if err != nil {
		return d, err
	}
	d.Desired = desired
	seen := map[string]bool{}
	for _, obj := range desired {
		setHelmMetadata(obj, r.Name, r.Namespace)
		c, err := diffObject(ctx, objs, obj)
		if err != nil {
			return d, err
		}
		seen[objectKey(obj)] = true
		if c != nil {
			d.Changes = append(d.Changes, *c)
		}
	}

	// Objects of the deployed release that the new render drops.
	if current != nil && deployed {
		previous, err := parseManifest(current.Manifest, r.Namespace, objs.Mapper)
		if err != nil {
			return d, err
		}
		for _, obj := range previous {
			if seen[objectKey(obj)] {
				continue
			}
			res, err := resourceFor(objs, obj)
			if err != nil {
				return d, err
			}
			live, err := res.Get(ctx, obj.GetName(), metav1.GetOptions{})
			if apierrors.IsNotFound(err) {
				continue
			}
			if err != nil {
				return d, err
			}
			before := toYAML(normalize(live), nil)
			d.Changes = append(d.Changes, change(Delete, live, unifiedDiff("live", "after apply", before, "")))
		}
	}
	sort.SliceStable(d.Changes, func(i, j int) bool { return d.Changes[i].ID() < d.Changes[j].ID() })
	return d, nil
}

// render dry-runs the install or upgrade that apply would run.
// install is true when no revision was ever deployed; replace when one exists
// all the same (a failed first install).
func render(ctx context.Context, cfg *action.Configuration, r stack.Release, ch *chart.Chart, values map[string]any, install, replace bool, strategy action.DryRunStrategy) (ri.Releaser, error) {
	if install {
		in := action.NewInstall(cfg)
		in.ReleaseName, in.Namespace = r.Name, r.Namespace
		in.Replace = replace
		in.DryRunStrategy = strategy
		in.TakeOwnership = r.Adopt
		return in.RunWithContext(ctx, ch, values)
	}
	up := action.NewUpgrade(cfg)
	up.Namespace = r.Namespace
	up.DryRunStrategy = strategy
	up.TakeOwnership = r.Adopt
	return up.RunWithContext(ctx, r.Name, ch, values)
}

// missingKind reports a render that failed because the cluster does not
// serve a kind the chart uses. Helm flattens the RESTMapper error into text.
func missingKind(err error) bool {
	return meta.IsNoMatchError(err) || strings.Contains(err.Error(), "no matches for kind")
}

// diffObject compares one desired object with its live state.
func diffObject(ctx context.Context, objs Objects, obj *unstructured.Unstructured) (*ObjectChange, error) {
	res, err := resourceFor(objs, obj)
	if meta.IsNoMatchError(err) {
		// A kind the cluster does not serve yet (its CRD comes with this
		// release or one it needs): no such object can exist.
		after := toYAML(normalize(obj), nil)
		c := change(Create, obj, unifiedDiff("live", "after apply", "", after))
		return &c, nil
	}
	if err != nil {
		return nil, err
	}
	live, err := res.Get(ctx, obj.GetName(), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		after := toYAML(normalize(obj), nil)
		c := change(Create, obj, unifiedDiff("live", "after apply", "", after))
		return &c, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", describe(obj), err)
	}
	merged, err := dryRunApply(ctx, res, obj)
	if err != nil {
		return nil, fmt.Errorf("dry-run apply of %s: %w", describe(obj), err)
	}
	liveN, mergedN := normalize(live), normalize(merged)
	before, after := toYAML(liveN, nil), toYAML(mergedN, liveN)
	if isSecret(obj) {
		before = toYAML(liveN, liveN) // values replaced on both sides
	}
	text := unifiedDiff("live", "after apply", before, after)
	if text == "" {
		return nil, nil
	}
	c := change(Update, live, text)
	return &c, nil
}

func change(a ChangeAction, obj *unstructured.Unstructured, text string) ObjectChange {
	gvk := obj.GroupVersionKind()
	return ObjectChange{Action: a, Group: gvk.Group, Version: gvk.Version, Kind: gvk.Kind,
		Namespace: obj.GetNamespace(), Name: obj.GetName(), Diff: text}
}

// parseManifest splits a rendered manifest into objects and fills in the
// release namespace for namespaced kinds without one.
func parseManifest(manifest, namespace string, mapper meta.RESTMapper) ([]*unstructured.Unstructured, error) {
	var out []*unstructured.Unstructured
	for _, doc := range splitYAML(manifest) {
		var m map[string]any
		if err := yaml.Unmarshal([]byte(doc), &m); err != nil {
			return nil, fmt.Errorf("parsing the rendered manifest: %w", err)
		}
		if len(m) == 0 {
			continue
		}
		obj := &unstructured.Unstructured{Object: m}
		mapping, err := mapper.RESTMapping(obj.GroupVersionKind().GroupKind(), obj.GroupVersionKind().Version)
		if meta.IsNoMatchError(err) {
			// Not served yet (see diffObject): its scope is unknown, so
			// keep the namespace the chart gave it.
			out = append(out, obj)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", describe(obj), err)
		}
		if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
			if obj.GetNamespace() == "" {
				obj.SetNamespace(namespace)
			}
		} else {
			obj.SetNamespace("")
		}
		out = append(out, obj)
	}
	return out, nil
}

func splitYAML(manifest string) []string {
	var docs []string
	var cur bytes.Buffer
	for _, line := range strings.Split(manifest, "\n") {
		if strings.TrimRight(line, " ") == "---" {
			docs = append(docs, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteString(line)
		cur.WriteByte('\n')
	}
	return append(docs, cur.String())
}

// setHelmMetadata adds what Helm adds before applying, so the dry run sees
// the same object.
func setHelmMetadata(obj *unstructured.Unstructured, name, namespace string) {
	labels := obj.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels["app.kubernetes.io/managed-by"] = "Helm"
	obj.SetLabels(labels)
	ann := obj.GetAnnotations()
	if ann == nil {
		ann = map[string]string{}
	}
	ann["meta.helm.sh/release-name"] = name
	ann["meta.helm.sh/release-namespace"] = namespace
	obj.SetAnnotations(ann)
}

func resourceFor(objs Objects, obj *unstructured.Unstructured) (dynamic.ResourceInterface, error) {
	gvk := obj.GroupVersionKind()
	mapping, err := objs.Mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", describe(obj), err)
	}
	if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
		return objs.Dynamic.Resource(mapping.Resource).Namespace(obj.GetNamespace()), nil
	}
	return objs.Dynamic.Resource(mapping.Resource), nil
}

func objectKey(obj *unstructured.Unstructured) string {
	gk := obj.GroupVersionKind().GroupKind()
	return gk.String() + "/" + obj.GetNamespace() + "/" + obj.GetName()
}

func describe(obj *unstructured.Unstructured) string {
	s := obj.GetKind() + " "
	if ns := obj.GetNamespace(); ns != "" {
		s += ns + "/"
	}
	return s + obj.GetName()
}

// normalize drops what the server maintains and an apply never sets.
func normalize(obj *unstructured.Unstructured) *unstructured.Unstructured {
	o := obj.DeepCopy()
	for _, f := range []string{"managedFields", "resourceVersion", "uid", "generation", "creationTimestamp", "selfLink"} {
		unstructured.RemoveNestedField(o.Object, "metadata", f)
	}
	if ann := o.GetAnnotations(); ann != nil {
		delete(ann, "kubectl.kubernetes.io/last-applied-configuration")
		if len(ann) == 0 {
			unstructured.RemoveNestedField(o.Object, "metadata", "annotations")
		} else {
			o.SetAnnotations(ann)
		}
	}
	unstructured.RemoveNestedField(o.Object, "status")
	return o
}

func isSecret(obj *unstructured.Unstructured) bool {
	gvk := obj.GroupVersionKind()
	return gvk.Group == "" && gvk.Kind == "Secret"
}

// Secret values are never shown, only whether each one changes.
const (
	hiddenValue   = "(hidden)"
	hiddenChanged = "(hidden, changed)"
)

// toYAML renders obj as YAML. For a Secret, data and stringData values are
// replaced by a marker: "(hidden, changed)" when they differ from base's.
func toYAML(obj *unstructured.Unstructured, base *unstructured.Unstructured) string {
	o := obj
	if isSecret(obj) {
		o = obj.DeepCopy()
		for _, field := range []string{"data", "stringData"} {
			vals, ok, _ := unstructured.NestedMap(o.Object, field)
			if !ok {
				continue
			}
			var baseVals map[string]any
			if base != nil {
				baseVals, _, _ = unstructured.NestedMap(base.Object, field)
			}
			for k, v := range vals {
				if bv, ok := baseVals[k]; base != nil && (!ok || bv != v) {
					vals[k] = hiddenChanged
				} else {
					vals[k] = hiddenValue
				}
			}
			_ = unstructured.SetNestedMap(o.Object, vals, field)
		}
	}
	b, err := yaml.Marshal(o.Object)
	if err != nil {
		return fmt.Sprintf("# cannot render: %v\n", err)
	}
	return string(b)
}

// WriteDiff prints diffs for the terminal.
func WriteDiff(w io.Writer, diffs []ReleaseDiff) (changed bool) {
	for _, d := range diffs {
		switch {
		case d.Orphan:
			fmt.Fprintf(w, "%-40s orphaned: no longer in the stack file (apply --prune uninstalls it)\n", d.ID)
			changed = true
			continue
		case d.Skipped != "":
			fmt.Fprintf(w, "%-40s skipped: %s\n", d.ID, d.Skipped)
			continue
		case len(d.Changes) == 0:
			fmt.Fprintf(w, "%-40s no changes\n", d.ID)
			continue
		}
		changed = true
		verb := "upgrade"
		if d.Install {
			verb = "install"
		}
		counts := map[ChangeAction]int{}
		for _, c := range d.Changes {
			counts[c.Action]++
		}
		fmt.Fprintf(w, "%-40s %s: %d to create, %d to update, %d to delete\n", d.ID, verb, counts[Create], counts[Update], counts[Delete])
		for _, c := range d.Changes {
			fmt.Fprintf(w, "\n# %s %s %s\n%s", c.Action, strings.TrimPrefix(schema.GroupKind{Group: c.Group, Kind: c.Kind}.String(), "."), nsName(c), c.Diff)
		}
		fmt.Fprintln(w)
	}
	return changed
}

func nsName(c ObjectChange) string {
	if c.Namespace == "" {
		return c.Name
	}
	return c.Namespace + "/" + c.Name
}
