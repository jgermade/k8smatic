package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/jgermade/k8smatic/internal/actions"
	"github.com/jgermade/k8smatic/internal/apply"
	"github.com/jgermade/k8smatic/internal/auth"
	"github.com/jgermade/k8smatic/internal/stackstore"
)

// ErrBusy is returned while another apply or rollback is running.
var ErrBusy = errors.New("another apply or rollback is running: try again when it ends")

// ApplyResult is what an apply from the UI did.
type ApplyResult struct {
	Outcomes []apply.Outcome `json:"outcomes"`
	// Log is apply's own output, one line per release.
	Log string `json:"log"`
}

// Every action is in the k8smatic audit log (who, what, outcome) besides the
// Kubernetes audit log, which sees the impersonated user.
func (s *Server) audit(u auth.User, action, target, detail string, err error) {
	if err != nil {
		detail = fmt.Sprintf("%s failed: %v", detail, err)
	}
	s.opts.Auth.Record(auth.Event{Actor: u.Email, Action: action, Target: target, Detail: detail})
}

func (s *Server) actionError(w http.ResponseWriter, u auth.User, what string, err error) {
	switch {
	case errors.Is(err, actions.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, apply.ErrUnknownRelease):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrNoStack), errors.Is(err, ErrBusy), errors.Is(err, apply.ErrRefused),
		errors.Is(err, stackstore.ErrNoStack), errors.Is(err, stackstore.ErrConflict),
		errors.Is(err, stackstore.ErrReadOnly):
		writeError(w, http.StatusConflict, err.Error())
	case errors.As(err, new(*stackstore.InvalidError)):
		// A stored stack that no longer validates: say what is wrong.
		writeError(w, http.StatusConflict, err.Error())
	default:
		s.clusterError(w, u, what, err)
	}
}

func (s *Server) act(w http.ResponseWriter, r *http.Request, u auth.User) {
	var req actions.Request
	if !decode(w, r, &req) {
		return
	}
	if err := actions.Check(req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.opts.Cluster.Act(r.Context(), Impersonation(u), req)
	detail := ""
	if req.Replicas != nil {
		detail = "replicas=" + strconv.Itoa(int(*req.Replicas))
	}
	s.audit(u, "cluster."+string(req.Action), req.Kind+" "+req.Namespace+"/"+req.Name, detail, err)
	if err != nil {
		s.actionError(w, u, string(req.Action), err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) applyStack(w http.ResponseWriter, r *http.Request, u auth.User) {
	var req struct{}
	if !decode(w, r, &req) {
		return
	}
	res, err := s.opts.Cluster.Apply(r.Context(), Impersonation(u))
	s.audit(u, "stack.apply", "", fmt.Sprintf("%d releases", len(res.Outcomes)), err)
	if err != nil {
		if errors.Is(err, ErrNoStack) || errors.Is(err, ErrBusy) || errors.Is(err, stackstore.ErrNoStack) ||
			errors.As(err, new(*stackstore.InvalidError)) {
			s.actionError(w, u, "apply", err)
			return
		}
		// Part of the stack may have been applied: say what, and why it stopped.
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "apply failed: " + err.Error(), "result": res})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func releaseID(r *http.Request) string {
	return r.PathValue("namespace") + "/" + r.PathValue("name")
}

func (s *Server) releaseHistory(w http.ResponseWriter, r *http.Request, u auth.User) {
	revs, err := s.opts.Cluster.History(r.Context(), Impersonation(u), releaseID(r))
	if err != nil {
		s.actionError(w, u, "history", err)
		return
	}
	writeJSON(w, http.StatusOK, revs)
}

func (s *Server) rollback(w http.ResponseWriter, r *http.Request, u auth.User) {
	var req struct {
		To int `json:"to"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.To < 0 {
		writeError(w, http.StatusBadRequest, "to must be a revision number, or 0 for the last good one")
		return
	}
	id := releaseID(r)
	res, err := s.opts.Cluster.Rollback(r.Context(), Impersonation(u), id, req.To)
	s.audit(u, "release.rollback", id, fmt.Sprintf("to=%d", res.To), err)
	if err != nil {
		s.actionError(w, u, "rollback", err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) getStack(w http.ResponseWriter, r *http.Request, u auth.User) {
	doc, err := s.opts.Cluster.StackDoc(r.Context(), Impersonation(u))
	if err != nil {
		s.actionError(w, u, "stack", err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

// maxStack bounds a saved stack; ConfigMaps hold at most 1 MiB anyway.
const maxStack = 256 << 10

func (s *Server) putStack(w http.ResponseWriter, r *http.Request, u auth.User) {
	var req struct {
		Text    string `json:"text"`
		Version string `json:"version"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxStack+4096)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if len(req.Text) > maxStack {
		writeError(w, http.StatusRequestEntityTooLarge, "the stack is larger than 256 KB")
		return
	}
	doc, err := s.opts.Cluster.SaveStack(r.Context(), Impersonation(u), req.Text, req.Version)
	var invalid *stackstore.InvalidError
	if errors.As(err, &invalid) {
		// Not saved, nothing changed: no audit entry.
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "the stack is not valid", "problems": invalid.Problems})
		return
	}
	target := doc.Location
	if target == "" {
		target = "stack"
	}
	s.audit(u, "stack.edit", target, fmt.Sprintf("%d bytes", len(req.Text)), err)
	if err != nil {
		s.actionError(w, u, "save stack", err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}
