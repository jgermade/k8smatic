package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http"

	"github.com/jgermade/k8smatic/internal/auth"
)

// The options are sent as the library builds them ({"publicKey": {...}},
// binary fields in base64url), which is what the browser's
// PublicKeyCredential.parseCreationOptionsFromJSON / parseRequestOptionsFromJSON
// take; the browser answers with credential.toJSON().

type ceremonyResponse struct {
	CeremonyID string `json:"ceremonyId"`
	Options    any    `json:"options"`
}

func (s *Server) passkeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	opts, id, err := s.opts.Auth.BeginPasskeyLogin()
	if err != nil {
		s.authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ceremonyResponse{id, opts})
}

func (s *Server) passkeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CeremonyID string          `json:"ceremonyId"`
		Credential json.RawMessage `json:"credential"`
	}
	if !decode(w, r, &req) {
		return
	}
	token, u, err := s.opts.Auth.FinishPasskeyLogin(r.Context(), req.CeremonyID, req.Credential)
	if err != nil {
		s.authError(w, err)
		return
	}
	s.setCookie(w, token)
	writeJSON(w, http.StatusOK, view(u))
}

func (s *Server) passkeyRegisterBegin(w http.ResponseWriter, _ *http.Request, u auth.User) {
	opts, id, err := s.opts.Auth.BeginPasskeyRegistration(u)
	if err != nil {
		s.authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ceremonyResponse{id, opts})
}

func (s *Server) passkeyRegisterFinish(w http.ResponseWriter, r *http.Request, u auth.User) {
	var req struct {
		CeremonyID string          `json:"ceremonyId"`
		Name       string          `json:"name"`
		Credential json.RawMessage `json:"credential"`
	}
	if !decode(w, r, &req) {
		return
	}
	c, err := s.opts.Auth.FinishPasskeyRegistration(r.Context(), u, req.CeremonyID, req.Name, req.Credential)
	if err != nil {
		s.authError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, PasskeyView{ID: base64.RawURLEncoding.EncodeToString(c.ID), Name: c.Name, CreatedAt: c.CreatedAt})
}

func (s *Server) removePasskey(w http.ResponseWriter, r *http.Request, u auth.User) {
	cred, err := base64.RawURLEncoding.DecodeString(r.PathValue("cred"))
	if err != nil {
		writeError(w, http.StatusNotFound, "passkey not found")
		return
	}
	if err := s.opts.Auth.RemovePasskey(r.Context(), u, r.PathValue("id"), cred); err != nil {
		s.authError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
