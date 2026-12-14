package apply

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"text/tabwriter"
	"time"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/kube"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"

	"github.com/jgermade/k8smatic/internal/stack"
)

// Errors Rollback and History wrap, so callers can tell a refusal from a
// failure.
var (
	// ErrUnknownRelease: not in the stack file, or not installed.
	ErrUnknownRelease = errors.New("unknown release")
	// ErrRefused: the rollback would leave the release where apply cannot
	// manage it, or there is nothing to go back to.
	ErrRefused = errors.New("rollback refused")
)

// Revision is one entry of a release's history.
type Revision struct {
	Number      int       `json:"revision"`
	Status      string    `json:"status"`
	Chart       string    `json:"chart"`
	AppVersion  string    `json:"appVersion,omitempty"`
	Updated     time.Time `json:"updated"`
	Description string    `json:"description,omitempty"`
	// Stack is true when the revision was made for this stack. Only those can
	// be rolled back to: the next apply would refuse any other.
	Stack bool `json:"stack"`
}

// RollbackOptions configures Rollback.
type RollbackOptions struct {
	// To is the revision to go back to; 0 means the last good one before the
	// current revision.
	To int
}

// RollbackResult says what Rollback did.
type RollbackResult struct {
	ID       string `json:"id"`
	From     int    `json:"from"`     // revision that was current
	To       int    `json:"to"`       // revision whose chart and values were restored
	Revision int    `json:"revision"` // the new revision the rollback created
}

// findRelease returns the stack's release with the given namespace/name ID.
func findRelease(s *stack.Stack, id string) (stack.Release, error) {
	for _, r := range s.Releases {
		if r.ID() == id {
			return r, nil
		}
	}
	return stack.Release{}, fmt.Errorf("%w: release %s is not in stack %q", ErrUnknownRelease, id, s.Metadata.Name)
}

func revisions(h Helm, s *stack.Stack, r stack.Release) (*action.Configuration, []*release.Release, error) {
	cfg, err := h.Config(r.Namespace)
	if err != nil {
		return nil, nil, err
	}
	revs, err := cfg.Releases.History(r.Name)
	if errors.Is(err, driver.ErrReleaseNotFound) || (err == nil && len(revs) == 0) {
		return nil, nil, fmt.Errorf("%w: release %s is not installed", ErrUnknownRelease, r.ID())
	}
	if err != nil {
		return nil, nil, err
	}
	var all []*release.Release
	for _, rv := range revs {
		if v1, ok := rv.(*release.Release); ok {
			all = append(all, v1)
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Version < all[j].Version })
	if len(all) == 0 || status(all[len(all)-1]) == string(rcommon.StatusUninstalled) {
		return nil, nil, fmt.Errorf("%w: release %s is not installed", ErrUnknownRelease, r.ID())
	}
	return cfg, all, nil
}

func status(r *release.Release) string {
	if r.Info == nil {
		return ""
	}
	return string(r.Info.Status)
}

// History lists a stack release's revisions, oldest first.
func History(h Helm, s *stack.Stack, id string) ([]Revision, error) {
	r, err := findRelease(s, id)
	if err != nil {
		return nil, err
	}
	_, all, err := revisions(h, s, r)
	if err != nil {
		return nil, err
	}
	out := make([]Revision, 0, len(all))
	for _, rv := range all {
		e := Revision{Number: rv.Version, Status: status(rv), Stack: rv.Labels[StackLabel] == s.Metadata.Name}
		if rv.Chart != nil && rv.Chart.Metadata != nil {
			e.Chart = rv.Chart.Metadata.Name + "-" + rv.Chart.Metadata.Version
			e.AppVersion = rv.Chart.Metadata.AppVersion
		}
		if rv.Info != nil {
			e.Updated = rv.Info.LastDeployed
			e.Description = rv.Info.Description
		}
		out = append(out, e)
	}
	return out, nil
}

// WriteHistory prints revisions as a table, newest first.
func WriteHistory(w io.Writer, revs []Revision) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "REVISION\tSTATUS\tCHART\tAPP VERSION\tUPDATED\tDESCRIPTION")
	for i := len(revs) - 1; i >= 0; i-- {
		r := revs[i]
		desc := r.Description
		if !r.Stack {
			desc += " (not from this stack)"
		}
		updated := ""
		if !r.Updated.IsZero() {
			updated = r.Updated.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\n", r.Number, r.Status, r.Chart, r.AppVersion, updated, desc)
	}
	tw.Flush()
}

// good reports whether a revision was deployed successfully at some point.
func good(r *release.Release) bool {
	s := status(r)
	return s == string(rcommon.StatusDeployed) || s == string(rcommon.StatusSuperseded)
}

// Rollback restores an earlier revision of a stack release. It is temporary
// by design: the stack file stays the source of truth, so the next apply
// returns the release to it (the restored revision carries its old digest).
func Rollback(ctx context.Context, h Helm, s *stack.Stack, id string, opts RollbackOptions) (RollbackResult, error) {
	res := RollbackResult{ID: id}
	r, err := findRelease(s, id)
	if err != nil {
		return res, err
	}
	cfg, all, err := revisions(h, s, r)
	if err != nil {
		return res, err
	}
	current := all[len(all)-1]
	res.From = current.Version
	if current.Labels[StackLabel] != s.Metadata.Name {
		return res, fmt.Errorf("%w: release %s does not belong to stack %q: run k8smatic apply first", ErrRefused, id, s.Metadata.Name)
	}

	var target *release.Release
	if opts.To == 0 {
		for i := len(all) - 2; i >= 0; i-- {
			if good(all[i]) {
				target = all[i]
				break
			}
		}
		if target == nil {
			return res, fmt.Errorf("%w: release %s has no earlier good revision to go back to", ErrRefused, id)
		}
	} else {
		for _, rv := range all {
			if rv.Version == opts.To {
				target = rv
			}
		}
		switch {
		case target == nil:
			return res, fmt.Errorf("%w: release %s has no revision %d", ErrRefused, id, opts.To)
		case target == current:
			return res, fmt.Errorf("%w: revision %d is the current one", ErrRefused, opts.To)
		case !good(target):
			return res, fmt.Errorf("%w: revision %d was never deployed (%s)", ErrRefused, opts.To, status(target))
		}
	}
	if target.Labels[StackLabel] != s.Metadata.Name {
		return res, fmt.Errorf("%w: revision %d was not made by stack %q: the next apply would refuse it", ErrRefused, target.Version, s.Metadata.Name)
	}
	res.To = target.Version

	rb := action.NewRollback(cfg)
	rb.Version = target.Version
	rb.ServerSideApply = "auto"
	rb.ForceConflicts = target.ApplyMethod == string(release.ApplyMethodServerSideApply)
	rb.WaitStrategy = kube.HookOnlyStrategy
	if r.ShouldWait() {
		rb.WaitStrategy = kube.StatusWatcherStrategy
	}
	rb.Timeout = r.TimeoutDuration()
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if err := rb.Run(r.Name); err != nil {
		return res, err
	}
	if last, err := cfg.Releases.Last(r.Name); err == nil {
		if v1, ok := last.(*release.Release); ok {
			res.Revision = v1.Version
		}
	}
	return res, nil
}
