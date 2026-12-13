package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/mail"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
)

// Errors returned to the HTTP layer, which maps them to responses.
var (
	ErrSetupDone     = errors.New("setup is already complete")
	ErrSetupRequired = errors.New("setup is not complete")
	ErrBadToken      = errors.New("invalid or expired setup token")
	ErrTokenLocked   = errors.New("too many wrong setup tokens: restart k8smatic to get a new one")
	ErrInvalidCode   = errors.New("invalid or expired code")
	ErrTooMany       = errors.New("too many requests: wait a moment and try again")
	ErrForbidden     = errors.New("only owners can do this")
	ErrLastOwner     = errors.New("there must always be at least one owner")
	ErrNotFound      = errors.New("user not found")
	ErrExists        = errors.New("a user with this email already exists")
	ErrInvalidEmail  = errors.New("invalid email address")
	ErrInvalidRole   = errors.New("unknown role")
	ErrInvalidSMTP   = errors.New("invalid SMTP settings")
	ErrMail          = errors.New("sending email failed")
)

// Limits and lifetimes.
const (
	SetupTokenTTL      = 30 * time.Minute
	maxTokenFailures   = 10
	CodeTTL            = 10 * time.Minute
	maxCodeAttempts    = 5
	codeMinInterval    = 30 * time.Second
	maxCodesPerHour    = 5
	SessionTTL         = 12 * time.Hour
	SessionIdleTimeout = 2 * time.Hour
)

// Options configures a Service.
type Options struct {
	Mailer Mailer
	Audit  Auditor
	// BaseURL is where users reach the UI, e.g. http://localhost:7979. It is
	// used in emails and is the passkey relying party (its host is the RP ID).
	BaseURL string
	// Now is time.Now outside tests.
	Now func() time.Time
}

// Service is the authentication core. It is safe for concurrent use.
type Service struct {
	store   Store
	mailer  Mailer
	audit   Auditor
	baseURL string
	now     func() time.Time
	wa      *webauthn.WebAuthn // nil without a BaseURL: passkeys off

	mu    sync.Mutex
	state State

	setupToken    []byte // sha256 of the token
	setupExpires  time.Time
	tokenFailures int
	setups        map[string]*pendingSetup
	smtpChanges   map[string]*pendingSetup // by owner ID
	codes         map[string]*pendingCode  // by email
	sent          map[string][]time.Time   // code emails per address, for rate limits
	sessions      map[[32]byte]*session
	ceremonies    map[string]*ceremony // passkey registrations/logins in progress
}

type pendingSetup struct {
	email   string
	smtp    SMTP
	code    pendingCode
	expires time.Time
}

type pendingCode struct {
	mac      []byte
	expires  time.Time
	attempts int
}

type session struct {
	userID   string
	created  time.Time
	lastSeen time.Time
}

// New loads the state from store.
func New(ctx context.Context, store Store, opts Options) (*Service, error) {
	st, err := store.Load(ctx)
	if err != nil {
		return nil, err
	}
	if len(st.Key) == 0 {
		st.Key = randomBytes(32) // persisted with the first save
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Audit == nil {
		opts.Audit = NopAuditor{}
	}
	if opts.Mailer == nil {
		opts.Mailer = SMTPMailer{}
	}
	wa, err := newWebAuthn(opts.BaseURL)
	if err != nil {
		return nil, err
	}
	return &Service{
		store: store, mailer: opts.Mailer, audit: opts.Audit, baseURL: opts.BaseURL, now: opts.Now, wa: wa,
		state:       st,
		setups:      map[string]*pendingSetup{},
		smtpChanges: map[string]*pendingSetup{},
		codes:       map[string]*pendingCode{},
		sent:        map[string][]time.Time{},
		sessions:    map[[32]byte]*session{},
		ceremonies:  map[string]*ceremony{},
	}, nil
}

// SetupRequired reports whether no owner exists yet.
func (s *Service) SetupRequired() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.hasOwner()
}

func (s *Service) hasOwner() bool {
	return slices.ContainsFunc(s.state.Users, func(u User) bool { return u.Role == Owner })
}

// NewSetupToken creates the one-time token printed to the terminal. Any
// previous token stops working.
func (s *Service) NewSetupToken() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hasOwner() {
		return "", ErrSetupDone
	}
	token := NewSetupTokenValue()
	sum := sha256.Sum256([]byte(token))
	s.setupToken, s.setupExpires, s.tokenFailures = sum[:], s.now().Add(SetupTokenTTL), 0
	return token, nil
}

// NewSetupTokenValue makes a random setup token, for an installer that stores
// only its hash (see SetupSecret and UseSetupToken).
func NewSetupTokenValue() string {
	return base64.RawURLEncoding.EncodeToString(randomBytes(18))
}

// UseSetupToken accepts the token whose sha256 is hash until expires. It
// replaces any previous token; failures are reset only for a new token.
func (s *Service) UseSetupToken(hash []byte, expires time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if subtle.ConstantTimeCompare(hash, s.setupToken) == 1 && expires.Equal(s.setupExpires) {
		return
	}
	s.setupToken, s.setupExpires, s.tokenFailures = append([]byte(nil), hash...), expires, 0
}

func sha256Sum(token string) [32]byte { return sha256.Sum256([]byte(token)) }

// CheckSetupToken verifies the token without consuming it, so the setup
// form can be unlocked before the owner fills it in.
func (s *Service) CheckSetupToken(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkTokenLocked(token)
}

func (s *Service) checkTokenLocked(token string) error {
	if s.hasOwner() {
		return ErrSetupDone
	}
	if s.tokenFailures >= maxTokenFailures {
		return ErrTokenLocked
	}
	sum := sha256.Sum256([]byte(token))
	if s.setupToken == nil || s.now().After(s.setupExpires) || subtle.ConstantTimeCompare(sum[:], s.setupToken) != 1 {
		s.tokenFailures++
		return ErrBadToken
	}
	return nil
}

// StartSetup checks the token, then sends a code to the owner's email through
// the given SMTP server. Nothing is stored until ConfirmSetup.
func (s *Service) StartSetup(ctx context.Context, token, email string, cfg SMTP) (string, error) {
	email, err := NormalizeEmail(email)
	if err != nil {
		return "", err
	}
	if cfg.Security == "" {
		cfg.Security = "starttls"
	}
	if err := cfg.Validate(); err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidSMTP, err)
	}
	s.mu.Lock()
	if err := s.checkTokenLocked(token); err != nil {
		s.mu.Unlock()
		return "", err
	}
	if err := s.rateLimitLocked(email); err != nil {
		s.mu.Unlock()
		return "", err
	}
	code := newCode()
	id := hex.EncodeToString(randomBytes(16))
	s.setups[id] = &pendingSetup{
		email: email, smtp: cfg, expires: s.now().Add(CodeTTL),
		code: pendingCode{mac: s.codeMAC("setup", email, code), expires: s.now().Add(CodeTTL)},
	}
	s.mu.Unlock()

	body := "Your k8smatic setup code is:\n\n    " + code + "\n\n" +
		"Enter it in the setup page to confirm this address and the mail server.\n" +
		"It expires in 10 minutes. If you did not start a k8smatic setup, ignore this email.\n"
	if err := s.mailer.Send(ctx, cfg, email, "k8smatic setup code", body); err != nil {
		s.mu.Lock()
		delete(s.setups, id)
		s.mu.Unlock()
		return "", fmt.Errorf("%w, check the SMTP settings: %w", ErrMail, err)
	}
	s.audit.Record(Event{Time: s.now(), Action: "setup.code_sent", Target: email})
	return id, nil
}

// ConfirmSetup checks the code. On success the owner and the SMTP settings
// are saved, setup mode ends and a session for the owner is returned.
func (s *Service) ConfirmSetup(ctx context.Context, setupID, code string) (string, User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hasOwner() {
		return "", User{}, ErrSetupDone
	}
	p, ok := s.setups[setupID]
	if !ok || s.now().After(p.expires) {
		delete(s.setups, setupID)
		return "", User{}, ErrInvalidCode
	}
	if !s.checkCodeLocked(&p.code, "setup", p.email, code) {
		if p.code.attempts >= maxCodeAttempts {
			delete(s.setups, setupID)
		}
		return "", User{}, ErrInvalidCode
	}
	owner := newUser(p.email, Owner, s.now())
	next := s.state
	next.Users = append(slices.Clone(next.Users), owner)
	smtp := p.smtp
	next.SMTP = &smtp
	if err := s.store.Save(ctx, next); err != nil {
		return "", User{}, err
	}
	s.state = next
	s.setups = map[string]*pendingSetup{}
	s.setupToken = nil
	s.audit.Record(Event{Time: s.now(), Actor: owner.Email, Action: "setup.completed", Target: owner.Email})
	return s.newSessionLocked(owner.ID), owner, nil
}

// RequestCode emails a sign-in code to a user. It answers the same whether
// the address belongs to a user or not, so it cannot be used to find users.
func (s *Service) RequestCode(ctx context.Context, email string) error {
	email, err := NormalizeEmail(email)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if !s.hasOwner() {
		s.mu.Unlock()
		return ErrSetupRequired
	}
	if err := s.rateLimitLocked(email); err != nil {
		s.mu.Unlock()
		return err
	}
	_, exists := s.userByEmailLocked(email)
	if !exists || s.state.SMTP == nil {
		s.mu.Unlock()
		return nil
	}
	code := newCode()
	s.codes[email] = &pendingCode{mac: s.codeMAC("login", email, code), expires: s.now().Add(CodeTTL)}
	cfg := *s.state.SMTP
	s.mu.Unlock()

	body := "Your k8smatic sign-in code is:\n\n    " + code + "\n\n" +
		"It expires in 10 minutes. If you did not try to sign in, ignore this email.\n"
	if s.baseURL != "" {
		body += "\n" + s.baseURL + "\n"
	}
	if err := s.mailer.Send(ctx, cfg, email, "k8smatic sign-in code", body); err != nil {
		// Not returned: the answer must not depend on whether the user exists.
		s.audit.Record(Event{Time: s.now(), Action: "login.code_failed", Target: email, Detail: err.Error()})
		return nil
	}
	s.audit.Record(Event{Time: s.now(), Action: "login.code_sent", Target: email})
	return nil
}

// VerifyCode signs a user in with an emailed code.
func (s *Service) VerifyCode(_ context.Context, email, code string) (string, User, error) {
	email, err := NormalizeEmail(email)
	if err != nil {
		return "", User{}, ErrInvalidCode
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.codes[email]
	if !ok {
		return "", User{}, ErrInvalidCode
	}
	if !s.checkCodeLocked(p, "login", email, code) {
		if p.attempts >= maxCodeAttempts || s.now().After(p.expires) {
			delete(s.codes, email)
		}
		s.audit.Record(Event{Time: s.now(), Action: "login.code_rejected", Target: email})
		return "", User{}, ErrInvalidCode
	}
	delete(s.codes, email)
	u, ok := s.userByEmailLocked(email)
	if !ok {
		return "", User{}, ErrInvalidCode
	}
	s.audit.Record(Event{Time: s.now(), Actor: u.Email, Action: "login.code"})
	return s.newSessionLocked(u.ID), u, nil
}

// Session returns the user of a valid session token and refreshes it.
func (s *Service) Session(token string) (User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := sha256.Sum256([]byte(token))
	sess, ok := s.sessions[key]
	if !ok {
		return User{}, false
	}
	now := s.now()
	if now.After(sess.created.Add(SessionTTL)) || now.After(sess.lastSeen.Add(SessionIdleTimeout)) {
		delete(s.sessions, key)
		return User{}, false
	}
	u, ok := s.userByIDLocked(sess.userID)
	if !ok { // removed while signed in
		delete(s.sessions, key)
		return User{}, false
	}
	sess.lastSeen = now
	return u, true
}

// Peek is Session without refreshing it: long-lived streams use it to notice a
// session that ended (logout, expiry, removed user) without keeping it alive.
func (s *Service) Peek(token string) (User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[sha256.Sum256([]byte(token))]
	if !ok {
		return User{}, false
	}
	now := s.now()
	if now.After(sess.created.Add(SessionTTL)) || now.After(sess.lastSeen.Add(SessionIdleTimeout)) {
		return User{}, false
	}
	return s.userByIDLocked(sess.userID)
}

// Logout ends a session.
func (s *Service) Logout(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, sha256.Sum256([]byte(token)))
}

// Users lists every user.
func (s *Service) Users() []User {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.state.Users)
}

// Invite adds a user and emails them; only owners can invite.
func (s *Service) Invite(ctx context.Context, actor User, email string, role Role) (User, error) {
	email, err := NormalizeEmail(email)
	if err != nil {
		return User{}, err
	}
	if !role.Valid() {
		return User{}, fmt.Errorf("%w %q", ErrInvalidRole, role)
	}
	s.mu.Lock()
	if err := s.requireOwnerLocked(actor); err != nil {
		s.mu.Unlock()
		return User{}, err
	}
	if _, exists := s.userByEmailLocked(email); exists {
		s.mu.Unlock()
		return User{}, ErrExists
	}
	u := newUser(email, role, s.now())
	next := s.state
	next.Users = append(slices.Clone(next.Users), u)
	if err := s.store.Save(ctx, next); err != nil {
		s.mu.Unlock()
		return User{}, err
	}
	s.state = next
	var cfg *SMTP
	if next.SMTP != nil {
		c := *next.SMTP
		cfg = &c
	}
	s.mu.Unlock()

	s.audit.Record(Event{Time: s.now(), Actor: actor.Email, Action: "user.invited", Target: email, Detail: string(role)})
	if cfg != nil {
		body := actor.Email + " invited you to manage a Kubernetes cluster with k8smatic as " + string(role) + ".\n\n" +
			"Sign in with this email address"
		if s.baseURL != "" {
			body += " at:\n\n    " + s.baseURL + "\n"
		} else {
			body += ".\n"
		}
		body += "\nYou will receive a one-time code, and can then register a passkey.\n"
		if err := s.mailer.Send(ctx, *cfg, email, "You are invited to k8smatic", body); err != nil {
			return u, fmt.Errorf("user added, but the invitation could not be sent (%w): %w", ErrMail, err)
		}
	}
	return u, nil
}

// SetRole changes a user's role; only owners can, and the last owner stays.
func (s *Service) SetRole(ctx context.Context, actor User, id string, role Role) (User, error) {
	if !role.Valid() {
		return User{}, fmt.Errorf("%w %q", ErrInvalidRole, role)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.requireOwnerLocked(actor); err != nil {
		return User{}, err
	}
	i := slices.IndexFunc(s.state.Users, func(u User) bool { return u.ID == id })
	if i < 0 {
		return User{}, ErrNotFound
	}
	if s.state.Users[i].Role == role {
		return s.state.Users[i], nil
	}
	if s.state.Users[i].Role == Owner && s.ownerCountLocked() == 1 {
		return User{}, ErrLastOwner
	}
	next := s.state
	next.Users = slices.Clone(next.Users)
	next.Users[i].Role = role
	if err := s.store.Save(ctx, next); err != nil {
		return User{}, err
	}
	s.state = next
	s.audit.Record(Event{Time: s.now(), Actor: actor.Email, Action: "user.role_changed", Target: next.Users[i].Email, Detail: string(role)})
	return next.Users[i], nil
}

// Remove deletes a user; only owners can, and the last owner stays.
func (s *Service) Remove(ctx context.Context, actor User, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.requireOwnerLocked(actor); err != nil {
		return err
	}
	i := slices.IndexFunc(s.state.Users, func(u User) bool { return u.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	if s.state.Users[i].Role == Owner && s.ownerCountLocked() == 1 {
		return ErrLastOwner
	}
	removed := s.state.Users[i]
	next := s.state
	next.Users = slices.Delete(slices.Clone(next.Users), i, i+1)
	if err := s.store.Save(ctx, next); err != nil {
		return err
	}
	s.state = next
	for k, sess := range s.sessions {
		if sess.userID == removed.ID {
			delete(s.sessions, k)
		}
	}
	s.audit.Record(Event{Time: s.now(), Actor: actor.Email, Action: "user.removed", Target: removed.Email})
	return nil
}

// requireOwnerLocked checks the actor's current role, not the one in a
// possibly stale copy.
func (s *Service) requireOwnerLocked(actor User) error {
	u, ok := s.userByIDLocked(actor.ID)
	if !ok || u.Role != Owner {
		return ErrForbidden
	}
	return nil
}

func (s *Service) ownerCountLocked() int {
	n := 0
	for _, u := range s.state.Users {
		if u.Role == Owner {
			n++
		}
	}
	return n
}

func (s *Service) userByEmailLocked(email string) (User, bool) {
	for _, u := range s.state.Users {
		if u.Email == email {
			return u, true
		}
	}
	return User{}, false
}

func (s *Service) userByIDLocked(id string) (User, bool) {
	for _, u := range s.state.Users {
		if u.ID == id {
			return u, true
		}
	}
	return User{}, false
}

func (s *Service) newSessionLocked(userID string) string {
	token := base64.RawURLEncoding.EncodeToString(randomBytes(32))
	now := s.now()
	s.sessions[sha256.Sum256([]byte(token))] = &session{userID: userID, created: now, lastSeen: now}
	return token
}

// rateLimitLocked allows one code email per address every 30 seconds and
// five per hour.
func (s *Service) rateLimitLocked(email string) error {
	now := s.now()
	recent := s.sent[email][:0]
	for _, t := range s.sent[email] {
		if now.Sub(t) < time.Hour {
			recent = append(recent, t)
		}
	}
	if len(recent) >= maxCodesPerHour || (len(recent) > 0 && now.Sub(recent[len(recent)-1]) < codeMinInterval) {
		s.sent[email] = recent
		return ErrTooMany
	}
	s.sent[email] = append(recent, now)
	return nil
}

func (s *Service) codeMAC(purpose, email, code string) []byte {
	m := hmac.New(sha256.New, s.state.Key)
	m.Write([]byte(purpose + "\x00" + email + "\x00" + code))
	return m.Sum(nil)
}

func (s *Service) checkCodeLocked(p *pendingCode, purpose, email, code string) bool {
	if s.now().After(p.expires) || p.attempts >= maxCodeAttempts {
		return false
	}
	p.attempts++
	return hmac.Equal(p.mac, s.codeMAC(purpose, email, strings.TrimSpace(code)))
}

// NormalizeEmail returns the lowercase bare address, refusing display names.
func NormalizeEmail(email string) (string, error) {
	email = strings.TrimSpace(email)
	a, err := mail.ParseAddress(email)
	if err != nil || a.Name != "" || a.Address != email || strings.ContainsAny(email, "\r\n<>") {
		return "", ErrInvalidEmail
	}
	return strings.ToLower(a.Address), nil
}

func newUser(email string, role Role, now time.Time) User {
	return User{
		ID: hex.EncodeToString(randomBytes(12)), Email: email, Role: role, CreatedAt: now,
		WebAuthnID: randomBytes(32),
	}
}

func newCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%06d", n.Int64())
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	return b
}
