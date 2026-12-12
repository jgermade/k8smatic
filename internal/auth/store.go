// Package auth holds k8smatic's web users and their authentication: setup
// mode, one-time codes by email, sessions, roles and passkeys.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Role is a user's role. There is always at least one owner.
type Role string

const (
	Owner Role = "owner"
	Admin Role = "admin"
)

// Valid reports whether r is a known role.
func (r Role) Valid() bool { return r == Owner || r == Admin }

// User is a person who can sign in.
type User struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Role      Role      `json:"role"`
	CreatedAt time.Time `json:"createdAt"`
	// WebAuthnID is the opaque user handle passkeys are bound to.
	WebAuthnID  []byte       `json:"webauthnId"`
	Credentials []Credential `json:"credentials,omitempty"`
}

// Credential is a registered passkey. Data is the library's credential
// record, stored as-is.
type Credential struct {
	ID        []byte          `json:"id"`
	Name      string          `json:"name"`
	CreatedAt time.Time       `json:"createdAt"`
	LastUsed  time.Time       `json:"lastUsed,omitzero"`
	Data      json.RawMessage `json:"data"`
}

// SMTP is the mail server used to send codes and invitations.
type SMTP struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	From     string `json:"from"`
	// Security is "starttls" (default), "tls" (implicit, usually port 465)
	// or "none" (only for local development, e.g. Mailpit).
	Security string `json:"security,omitempty"`
}

// State is everything auth persists.
type State struct {
	Version int    `json:"version"`
	Users   []User `json:"users"`
	SMTP    *SMTP  `json:"smtp,omitempty"`
	// Key signs one-time codes and sessions; generated on first save.
	Key []byte `json:"key"`
}

const stateVersion = 1

// Store loads and saves the whole state. Saves replace it atomically.
type Store interface {
	Load(ctx context.Context) (State, error)
	Save(ctx context.Context, s State) error
}

// FileStore keeps the state in a JSON file readable only by its owner
// (local mode). The in-cluster mode stores it in a Secret instead.
type FileStore struct{ Path string }

// Load returns an empty state when the file does not exist yet.
func (f FileStore) Load(context.Context) (State, error) {
	data, err := os.ReadFile(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return State{Version: stateVersion}, nil
	}
	if err != nil {
		return State{}, err
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return State{}, fmt.Errorf("parsing %s: %w", f.Path, err)
	}
	if s.Version != stateVersion {
		return State{}, fmt.Errorf("%s has version %d, this k8smatic understands %d", f.Path, s.Version, stateVersion)
	}
	return s, nil
}

// Save writes the state with mode 0600 through a temporary file.
func (f FileStore) Save(_ context.Context, s State) error {
	s.Version = stateVersion
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(f.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".auth-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), f.Path)
}
