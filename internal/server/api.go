package server

import (
	"encoding/base64"
	"net/http"
	"time"

	"k8s.io/client-go/rest"

	"github.com/jgermade/k8smatic/internal/auth"
)

// UserView is a user as the API shows it: no WebAuthn handles or key data.
type UserView struct {
	ID        string        `json:"id"`
	Email     string        `json:"email"`
	Role      auth.Role     `json:"role"`
	CreatedAt time.Time     `json:"createdAt"`
	Passkeys  []PasskeyView `json:"passkeys"`
}

// PasskeyView describes a registered passkey.
type PasskeyView struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	CreatedAt time.Time  `json:"createdAt"`
	LastUsed  *time.Time `json:"lastUsed,omitempty"`
}

func view(u auth.User) UserView {
	v := UserView{ID: u.ID, Email: u.Email, Role: u.Role, CreatedAt: u.CreatedAt, Passkeys: []PasskeyView{}}
	for _, c := range u.Credentials {
		p := PasskeyView{ID: base64.RawURLEncoding.EncodeToString(c.ID), Name: c.Name, CreatedAt: c.CreatedAt}
		if !c.LastUsed.IsZero() {
			t := c.LastUsed
			p.LastUsed = &t
		}
		v.Passkeys = append(v.Passkeys, p)
	}
	return v
}

// Impersonation returns the Kubernetes identity of a web user.
func Impersonation(u auth.User) rest.ImpersonationConfig {
	group := GroupAdmins
	if u.Role == auth.Owner {
		group = GroupOwners
	}
	return rest.ImpersonationConfig{UserName: "k8smatic:" + u.Email, Groups: []string{group}}
}

type stateResponse struct {
	SetupRequired bool       `json:"setupRequired"`
	User          *UserView  `json:"user"`
	SetupSMTP     *SetupSMTP `json:"setupSmtp,omitempty"`
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	resp := stateResponse{SetupRequired: s.opts.Auth.SetupRequired()}
	if resp.SetupRequired {
		resp.SetupSMTP = s.opts.SetupSMTP
	}
	if c, err := r.Cookie(SessionCookie); err == nil {
		if u, ok := s.opts.Auth.Session(c.Value); ok {
			v := view(u)
			resp.User = &v
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) setupToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := s.opts.Auth.CheckSetupToken(req.Token); err != nil {
		s.authError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) setupStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string    `json:"token"`
		Email string    `json:"email"`
		SMTP  auth.SMTP `json:"smtp"`
	}
	if !decode(w, r, &req) {
		return
	}
	id, err := s.opts.Auth.StartSetup(r.Context(), req.Token, req.Email, req.SMTP)
	if err != nil {
		s.authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"setupId": id})
}

func (s *Server) setupConfirm(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SetupID string `json:"setupId"`
		Code    string `json:"code"`
	}
	if !decode(w, r, &req) {
		return
	}
	token, u, err := s.opts.Auth.ConfirmSetup(r.Context(), req.SetupID, req.Code)
	if err != nil {
		s.authError(w, err)
		return
	}
	s.setCookie(w, token)
	writeJSON(w, http.StatusOK, view(u))
}

func (s *Server) loginCode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := s.opts.Auth.RequestCode(r.Context(), req.Email); err != nil {
		s.authError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) loginVerify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
		Code  string `json:"code"`
	}
	if !decode(w, r, &req) {
		return
	}
	token, u, err := s.opts.Auth.VerifyCode(r.Context(), req.Email, req.Code)
	if err != nil {
		s.authError(w, err)
		return
	}
	s.setCookie(w, token)
	writeJSON(w, http.StatusOK, view(u))
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(SessionCookie); err == nil {
		s.opts.Auth.Logout(c.Value)
	}
	s.clearCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) me(w http.ResponseWriter, _ *http.Request, u auth.User) {
	writeJSON(w, http.StatusOK, view(u))
}

func (s *Server) listUsers(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	users := s.opts.Auth.Users()
	out := make([]UserView, 0, len(users))
	for _, u := range users {
		out = append(out, view(u))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) inviteUser(w http.ResponseWriter, r *http.Request, actor auth.User) {
	var req struct {
		Email string    `json:"email"`
		Role  auth.Role `json:"role"`
	}
	if !decode(w, r, &req) {
		return
	}
	u, err := s.opts.Auth.Invite(r.Context(), actor, req.Email, req.Role)
	if err != nil && u.ID == "" {
		s.authError(w, err)
		return
	}
	resp := map[string]any{"user": view(u)}
	if err != nil { // added, but the email failed
		resp["warning"] = err.Error()
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) setRole(w http.ResponseWriter, r *http.Request, actor auth.User) {
	var req struct {
		Role auth.Role `json:"role"`
	}
	if !decode(w, r, &req) {
		return
	}
	u, err := s.opts.Auth.SetRole(r.Context(), actor, r.PathValue("id"), req.Role)
	if err != nil {
		s.authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view(u))
}

func (s *Server) removeUser(w http.ResponseWriter, r *http.Request, actor auth.User) {
	if err := s.opts.Auth.Remove(r.Context(), actor, r.PathValue("id")); err != nil {
		s.authError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) clusterStatus(w http.ResponseWriter, r *http.Request, u auth.User) {
	if s.opts.Cluster == nil {
		writeError(w, http.StatusServiceUnavailable, "no cluster configured")
		return
	}
	rep, err := s.opts.Cluster.Status(r.Context(), Impersonation(u))
	if err != nil {
		s.opts.Logger.Warn("cluster status failed", "user", u.Email, "err", err)
		writeError(w, http.StatusBadGateway, "cluster request failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// getSMTP shows the mail server to owners, without its password.
func (s *Server) getSMTP(w http.ResponseWriter, r *http.Request, actor auth.User) {
	v, err := s.opts.Auth.SMTPSettings(actor)
	if err != nil {
		s.authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// startSMTP sends a code through new mail settings to the owner; an empty
// password keeps the stored one (same host and username only).
func (s *Server) startSMTP(w http.ResponseWriter, r *http.Request, actor auth.User) {
	var req auth.SMTP
	if !decode(w, r, &req) {
		return
	}
	if err := s.opts.Auth.StartSMTPChange(r.Context(), actor, req); err != nil {
		s.authError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"sentTo": actor.Email})
}

// confirmSMTP saves the pending mail settings once the code matches.
func (s *Server) confirmSMTP(w http.ResponseWriter, r *http.Request, actor auth.User) {
	var req struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &req) {
		return
	}
	v, err := s.opts.Auth.ConfirmSMTPChange(r.Context(), actor, req.Code)
	if err != nil {
		s.authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}
