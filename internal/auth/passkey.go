package auth

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// Passkey errors.
var (
	ErrPasskeysOff     = errors.New("passkeys are not available: the UI has no stable origin")
	ErrPasskeyRejected = errors.New("the passkey was not accepted")
)

const (
	ceremonyTTL   = 5 * time.Minute
	maxCeremonies = 1000 // login begins are unauthenticated: bound the memory they use
	maxPasskeys   = 20
)

// ceremony is a passkey registration or login in progress.
type ceremony struct {
	register bool
	userID   string // registrations only
	data     webauthn.SessionData
	expires  time.Time
}

// newWebAuthn builds the relying party from the UI's origin. The RP ID is the
// origin's host name: WebAuthn refuses IP addresses, so local mode uses
// http://localhost:<port>.
func newWebAuthn(baseURL string) (*webauthn.WebAuthn, error) {
	if baseURL == "" {
		return nil, nil
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("invalid base URL %q", baseURL)
	}
	return webauthn.New(&webauthn.Config{
		RPID:          u.Hostname(),
		RPDisplayName: "k8smatic",
		RPOrigins:     []string{u.Scheme + "://" + u.Host},
	})
}

// waUser adapts a User to the library.
type waUser struct{ u User }

func (w waUser) WebAuthnID() []byte          { return w.u.WebAuthnID }
func (w waUser) WebAuthnName() string        { return w.u.Email }
func (w waUser) WebAuthnDisplayName() string { return w.u.Email }
func (w waUser) WebAuthnCredentials() []webauthn.Credential {
	out := make([]webauthn.Credential, 0, len(w.u.Credentials))
	for _, c := range w.u.Credentials {
		var wc webauthn.Credential
		if json.Unmarshal(c.Data, &wc) == nil {
			out = append(out, wc)
		}
	}
	return out
}

// BeginPasskeyRegistration returns the options for navigator.credentials.create
// and the ceremony id to finish it with.
func (s *Service) BeginPasskeyRegistration(actor User) (*protocol.CredentialCreation, string, error) {
	if s.wa == nil {
		return nil, "", ErrPasskeysOff
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.userByIDLocked(actor.ID)
	if !ok {
		return nil, "", ErrNotFound
	}
	if len(u.Credentials) >= maxPasskeys {
		return nil, "", fmt.Errorf("%w: at most %d passkeys per user", ErrTooMany, maxPasskeys)
	}
	wu := waUser{u}
	exclude := make([]protocol.CredentialDescriptor, 0, len(u.Credentials))
	for _, c := range wu.WebAuthnCredentials() {
		exclude = append(exclude, c.Descriptor())
	}
	creation, data, err := s.wa.BeginRegistration(wu,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification:   protocol.VerificationRequired,
		}),
		webauthn.WithExclusions(exclude),
	)
	if err != nil {
		return nil, "", err
	}
	id, err := s.addCeremonyLocked(&ceremony{register: true, userID: u.ID, data: *data})
	if err != nil {
		return nil, "", err
	}
	return creation, id, nil
}

// FinishPasskeyRegistration verifies the browser's response and stores the
// passkey under name.
func (s *Service) FinishPasskeyRegistration(ctx context.Context, actor User, ceremonyID, name string, response []byte) (Credential, error) {
	if s.wa == nil {
		return Credential{}, ErrPasskeysOff
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(response)
	if err != nil {
		return Credential{}, fmt.Errorf("%w: %v", ErrPasskeyRejected, err)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Passkey"
	}
	if len(name) > 64 {
		name = name[:64]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.takeCeremonyLocked(ceremonyID)
	if !ok || !c.register || c.userID != actor.ID {
		return Credential{}, ErrPasskeyRejected
	}
	i := slices.IndexFunc(s.state.Users, func(u User) bool { return u.ID == actor.ID })
	if i < 0 {
		return Credential{}, ErrNotFound
	}
	wc, err := s.wa.CreateCredential(waUser{s.state.Users[i]}, c.data, parsed)
	if err != nil {
		return Credential{}, fmt.Errorf("%w: %v", ErrPasskeyRejected, err)
	}
	for _, u := range s.state.Users {
		for _, existing := range u.Credentials {
			if bytes.Equal(existing.ID, wc.ID) {
				return Credential{}, fmt.Errorf("%w: this passkey is already registered", ErrPasskeyRejected)
			}
		}
	}
	data, err := json.Marshal(wc)
	if err != nil {
		return Credential{}, err
	}
	cred := Credential{ID: wc.ID, Name: name, CreatedAt: s.now(), Data: data}
	next := s.state
	next.Users = slices.Clone(next.Users)
	next.Users[i].Credentials = append(slices.Clone(next.Users[i].Credentials), cred)
	if err := s.store.Save(ctx, next); err != nil {
		return Credential{}, err
	}
	s.state = next
	s.audit.Record(Event{Time: s.now(), Actor: actor.Email, Action: "passkey.registered", Target: actor.Email, Detail: name})
	return cred, nil
}

// BeginPasskeyLogin returns options for navigator.credentials.get with no
// user named: the passkey itself says whose it is.
func (s *Service) BeginPasskeyLogin() (*protocol.CredentialAssertion, string, error) {
	if s.wa == nil {
		return nil, "", ErrPasskeysOff
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasOwner() {
		return nil, "", ErrSetupRequired
	}
	assertion, data, err := s.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, "", err
	}
	id, err := s.addCeremonyLocked(&ceremony{data: *data})
	if err != nil {
		return nil, "", err
	}
	return assertion, id, nil
}

// FinishPasskeyLogin verifies the assertion and returns a new session.
func (s *Service) FinishPasskeyLogin(ctx context.Context, ceremonyID string, response []byte) (string, User, error) {
	if s.wa == nil {
		return "", User{}, ErrPasskeysOff
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return "", User{}, ErrPasskeyRejected
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.takeCeremonyLocked(ceremonyID)
	if !ok || c.register {
		return "", User{}, ErrPasskeyRejected
	}
	var found User
	wu, wc, err := s.wa.ValidatePasskeyLogin(func(rawID, handle []byte) (webauthn.User, error) {
		for _, u := range s.state.Users {
			if bytes.Equal(u.WebAuthnID, handle) {
				found = u
				return waUser{u}, nil
			}
		}
		return nil, errors.New("unknown user handle")
	}, c.data, parsed)
	if err != nil || wu == nil {
		s.audit.Record(Event{Time: s.now(), Action: "login.passkey_rejected"})
		return "", User{}, ErrPasskeyRejected
	}
	if wc.Authenticator.CloneWarning {
		s.audit.Record(Event{Time: s.now(), Actor: found.Email, Action: "login.passkey_clone_warning"})
		return "", User{}, fmt.Errorf("%w: its signature counter went backwards, it may have been copied", ErrPasskeyRejected)
	}

	// Store the new signature counter and the last use.
	i := slices.IndexFunc(s.state.Users, func(u User) bool { return u.ID == found.ID })
	j := slices.IndexFunc(found.Credentials, func(c Credential) bool { return bytes.Equal(c.ID, wc.ID) })
	if i >= 0 && j >= 0 {
		data, err := json.Marshal(wc)
		if err != nil {
			return "", User{}, err
		}
		next := s.state
		next.Users = slices.Clone(next.Users)
		creds := slices.Clone(next.Users[i].Credentials)
		creds[j].Data, creds[j].LastUsed = data, s.now()
		next.Users[i].Credentials = creds
		if err := s.store.Save(ctx, next); err != nil {
			return "", User{}, err
		}
		s.state = next
		found = next.Users[i]
	}
	s.audit.Record(Event{Time: s.now(), Actor: found.Email, Action: "login.passkey"})
	return s.newSessionLocked(found.ID), found, nil
}

// RemovePasskey deletes a passkey. Users manage their own; owners can also
// remove anyone's (e.g. a lost device).
func (s *Service) RemovePasskey(ctx context.Context, actor User, userID string, credID []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if actor.ID != userID {
		if err := s.requireOwnerLocked(actor); err != nil {
			return err
		}
	}
	i := slices.IndexFunc(s.state.Users, func(u User) bool { return u.ID == userID })
	if i < 0 {
		return ErrNotFound
	}
	j := slices.IndexFunc(s.state.Users[i].Credentials, func(c Credential) bool { return bytes.Equal(c.ID, credID) })
	if j < 0 {
		return ErrNotFound
	}
	next := s.state
	next.Users = slices.Clone(next.Users)
	removed := next.Users[i].Credentials[j]
	next.Users[i].Credentials = slices.Delete(slices.Clone(next.Users[i].Credentials), j, j+1)
	if err := s.store.Save(ctx, next); err != nil {
		return err
	}
	s.state = next
	s.audit.Record(Event{Time: s.now(), Actor: actor.Email, Action: "passkey.removed", Target: next.Users[i].Email, Detail: removed.Name})
	return nil
}

func (s *Service) addCeremonyLocked(c *ceremony) (string, error) {
	now := s.now()
	for id, old := range s.ceremonies {
		if now.After(old.expires) {
			delete(s.ceremonies, id)
		}
	}
	if len(s.ceremonies) >= maxCeremonies {
		return "", ErrTooMany
	}
	c.expires = now.Add(ceremonyTTL)
	id := hex.EncodeToString(randomBytes(16))
	s.ceremonies[id] = c
	return id, nil
}

// takeCeremonyLocked returns a ceremony and forgets it: each challenge is
// usable once.
func (s *Service) takeCeremonyLocked(id string) (*ceremony, bool) {
	c, ok := s.ceremonies[id]
	delete(s.ceremonies, id)
	if !ok || s.now().After(c.expires) {
		return nil, false
	}
	return c, true
}
