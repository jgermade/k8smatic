package server

import (
	"errors"
	"net/http"
	"strconv"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/jgermade/k8smatic/internal/auth"
	"github.com/jgermade/k8smatic/internal/inspect"
)

// The details panel's read-only views. Each runs as the signed-in user, so
// the API server's RBAC decides what they may read.

func (s *Server) inspectEvents(w http.ResponseWriter, r *http.Request, u auth.User) {
	ids := r.URL.Query()["id"]
	if len(ids) == 0 || len(ids) > inspect.MaxRefs {
		writeError(w, http.StatusBadRequest, "name between 1 and 50 objects with id=")
		return
	}
	refs := make([]inspect.Ref, 0, len(ids))
	for _, id := range ids {
		ref, err := inspect.ParseRef(id)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		refs = append(refs, ref)
	}
	events, err := s.opts.Cluster.Events(r.Context(), Impersonation(u), refs)
	if err != nil {
		s.clusterError(w, u, "events", err)
		return
	}
	writeJSON(w, http.StatusOK, events)
}

func (s *Server) inspectLogs(w http.ResponseWriter, r *http.Request, u auth.User) {
	q := r.URL.Query()
	ns, pod := q.Get("namespace"), q.Get("pod")
	if ns == "" || pod == "" {
		writeError(w, http.StatusBadRequest, "namespace and pod are required")
		return
	}
	tail := int64(500)
	if t := q.Get("tail"); t != "" {
		n, err := strconv.ParseInt(t, 10, 64)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "tail must be a positive number")
			return
		}
		tail = n
	}
	logs, err := s.opts.Cluster.Logs(r.Context(), Impersonation(u), ns, pod, q.Get("container"), tail)
	if errors.Is(err, inspect.ErrNoContainer) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		// A container that has not started has no logs yet: say so with
		// the container list, so the panel can still offer the others.
		if apierrors.IsBadRequest(err) && len(logs.Containers) > 0 {
			writeJSON(w, http.StatusOK, inspect.Logs{Containers: logs.Containers, Container: logs.Container, Text: "", Unavailable: err.Error()})
			return
		}
		s.clusterError(w, u, "logs", err)
		return
	}
	writeJSON(w, http.StatusOK, logs)
}

func (s *Server) inspectRelease(w http.ResponseWriter, r *http.Request, u auth.User) {
	q := r.URL.Query()
	ns, name := q.Get("namespace"), q.Get("name")
	if ns == "" || name == "" {
		writeError(w, http.StatusBadRequest, "namespace and name are required")
		return
	}
	rel, err := s.opts.Cluster.Release(r.Context(), Impersonation(u), ns, name)
	if err != nil {
		s.clusterError(w, u, "release", err)
		return
	}
	writeJSON(w, http.StatusOK, rel)
}

// clusterError maps cluster errors to responses. Messages from the API
// server are shown: they name the object and the missing permission.
func (s *Server) clusterError(w http.ResponseWriter, u auth.User, what string, err error) {
	switch {
	case apierrors.IsNotFound(err):
		writeError(w, http.StatusNotFound, err.Error())
	case apierrors.IsForbidden(err):
		writeError(w, http.StatusForbidden, err.Error())
	default:
		s.opts.Logger.Warn("cluster read failed", "what", what, "user", u.Email, "err", err)
		writeError(w, http.StatusBadGateway, "cluster request failed: "+err.Error())
	}
}
