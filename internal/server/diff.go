package server

import (
	"errors"
	"net/http"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/jgermade/k8smatic/internal/apply"
	"github.com/jgermade/k8smatic/internal/auth"
	"github.com/jgermade/k8smatic/internal/graph"
)

// ErrNoStack is returned by Cluster.Diff when the server has no stack file
// to compare the cluster with.
var ErrNoStack = errors.New("no stack file to compare with: start the UI with `k8smatic ui -f stack.yaml`")

// Plan is what applying the stack file would do, for the graph's visual diff.
type Plan struct {
	Stack    string              `json:"stack"`
	Releases []apply.ReleaseDiff `json:"releases"`
	// Graph is built from the rendered objects, so objects that would be
	// created are drawn with their edges. Like the live graph, it carries no
	// object contents.
	Graph graph.Graph `json:"graph"`
	At    time.Time   `json:"at"`
}

// NewPlan builds a Plan from diff results.
func NewPlan(stackName string, diffs []apply.ReleaseDiff) Plan {
	p := Plan{Stack: stackName, Releases: diffs, At: time.Now().UTC()}
	if p.Releases == nil {
		p.Releases = []apply.ReleaseDiff{}
	}
	var objs []*unstructured.Unstructured
	for _, d := range diffs {
		objs = append(objs, d.Desired...)
	}
	p.Graph = graph.Build(objs)
	return p
}

func (s *Server) diff(w http.ResponseWriter, r *http.Request, u auth.User) {
	plan, err := s.opts.Cluster.Diff(r.Context(), Impersonation(u))
	switch {
	case errors.Is(err, ErrNoStack):
		writeError(w, http.StatusConflict, err.Error())
	case err != nil:
		s.opts.Logger.Warn("diff failed", "user", u.Email, "err", err)
		writeError(w, http.StatusBadGateway, "diff failed: "+err.Error())
	default:
		writeJSON(w, http.StatusOK, plan)
	}
}
