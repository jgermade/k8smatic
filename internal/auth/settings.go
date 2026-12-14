package auth

import (
	"context"
	"fmt"
	"strconv"
)

// SMTPView is the mail server as owners see it: the password never leaves
// k8smatic, only whether one is set.
type SMTPView struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	From        string `json:"from"`
	Security    string `json:"security"`
	HasPassword bool   `json:"hasPassword"`
}

func smtpView(c SMTP) SMTPView {
	if c.Security == "" {
		c.Security = "starttls"
	}
	return SMTPView{Host: c.Host, Port: c.Port, Username: c.Username, From: c.From, Security: c.Security, HasPassword: c.Password != ""}
}

// SMTPSettings returns the mail server; only owners can read it.
func (s *Service) SMTPSettings(actor User) (SMTPView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.requireOwnerLocked(actor); err != nil {
		return SMTPView{}, err
	}
	if s.state.SMTP == nil {
		return SMTPView{Security: "starttls", Port: 587}, nil
	}
	return smtpView(*s.state.SMTP), nil
}

// StartSMTPChange checks new mail settings by sending a code through them
// to the owner making the change. Nothing is saved until ConfirmSMTPChange,
// so a wrong server never replaces a working one.
//
// An empty password keeps the stored one, but only for the same host and
// username: the stored password is never sent to another server.
func (s *Service) StartSMTPChange(ctx context.Context, actor User, cfg SMTP) error {
	if cfg.Security == "" {
		cfg.Security = "starttls"
	}
	s.mu.Lock()
	if err := s.requireOwnerLocked(actor); err != nil {
		s.mu.Unlock()
		return err
	}
	if cur := s.state.SMTP; cfg.Password == "" && cur != nil && cur.Password != "" {
		if cur.Host == cfg.Host && cur.Username == cfg.Username {
			cfg.Password = cur.Password
		} else if cfg.Username != "" {
			s.mu.Unlock()
			return fmt.Errorf("%w: enter the password again for a new host or username", ErrInvalidSMTP)
		}
	}
	if err := cfg.Validate(); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("%w: %w", ErrInvalidSMTP, err)
	}
	u, _ := s.userByIDLocked(actor.ID)
	// Its own budget (same limits), so signing in with a code just before
	// does not block it.
	if err := s.rateLimitLocked("settings:" + u.Email); err != nil {
		s.mu.Unlock()
		return err
	}
	code := newCode()
	s.smtpChanges[u.ID] = &pendingSetup{
		email: u.Email, smtp: cfg, expires: s.now().Add(CodeTTL),
		code: pendingCode{mac: s.codeMAC("smtp", u.Email, code), expires: s.now().Add(CodeTTL)},
	}
	s.mu.Unlock()

	body := "Your k8smatic code to change the mail server is:\n\n    " + code + "\n\n" +
		"Enter it in the Settings page to confirm that this server delivers email.\n" +
		"It expires in 10 minutes. If you did not change the mail server, ignore this email.\n"
	if err := s.mailer.Send(ctx, cfg, u.Email, "k8smatic mail server check", body); err != nil {
		s.mu.Lock()
		delete(s.smtpChanges, u.ID)
		s.mu.Unlock()
		return fmt.Errorf("%w, check the SMTP settings: %w", ErrMail, err)
	}
	s.audit.Record(Event{Time: s.now(), Actor: u.Email, Action: "settings.smtp_code_sent", Target: hostPort(cfg)})
	return nil
}

// ConfirmSMTPChange saves the settings of the owner's pending change once
// the emailed code matches.
func (s *Service) ConfirmSMTPChange(ctx context.Context, actor User, code string) (SMTPView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.requireOwnerLocked(actor); err != nil {
		return SMTPView{}, err
	}
	p, ok := s.smtpChanges[actor.ID]
	if !ok || s.now().After(p.expires) {
		delete(s.smtpChanges, actor.ID)
		return SMTPView{}, ErrInvalidCode
	}
	if !s.checkCodeLocked(&p.code, "smtp", p.email, code) {
		if p.code.attempts >= maxCodeAttempts {
			delete(s.smtpChanges, actor.ID)
		}
		return SMTPView{}, ErrInvalidCode
	}
	next := s.state
	cfg := p.smtp
	next.SMTP = &cfg
	if err := s.store.Save(ctx, next); err != nil {
		return SMTPView{}, err
	}
	s.state = next
	delete(s.smtpChanges, actor.ID)
	s.audit.Record(Event{Time: s.now(), Actor: p.email, Action: "settings.smtp", Target: hostPort(cfg)})
	return smtpView(cfg), nil
}

func hostPort(c SMTP) string { return c.Host + ":" + strconv.Itoa(c.Port) }
