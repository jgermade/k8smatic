package auth

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// Mailer sends one plain-text email through the given server.
type Mailer interface {
	Send(ctx context.Context, cfg SMTP, to, subject, body string) error
}

// SMTPMailer sends mail with net/smtp.
type SMTPMailer struct {
	// RootCAs overrides the system roots (tests).
	RootCAs *x509.CertPool
}

// Validate checks an SMTP configuration before it is used.
func (cfg SMTP) Validate() error {
	var errs []error
	if cfg.Host == "" {
		errs = append(errs, errors.New("SMTP host is required"))
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		errs = append(errs, errors.New("SMTP port must be between 1 and 65535"))
	}
	if _, err := mail.ParseAddress(cfg.From); err != nil {
		errs = append(errs, fmt.Errorf("from address %q is not valid", cfg.From))
	}
	switch cfg.Security {
	case "", "starttls", "tls", "none":
	default:
		errs = append(errs, fmt.Errorf("security must be starttls, tls or none, got %q", cfg.Security))
	}
	if cfg.Security == "none" && cfg.Username != "" && !isLocalHost(cfg.Host) {
		errs = append(errs, errors.New("refusing to send an SMTP password without TLS to a remote server"))
	}
	return errors.Join(errs...)
}

func isLocalHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// Send delivers the message or returns the server's error.
func (m SMTPMailer) Send(ctx context.Context, cfg SMTP, to, subject, body string) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if _, err := mail.ParseAddress(to); err != nil {
		return fmt.Errorf("recipient %q is not valid", to)
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	deadline := time.Now().Add(30 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	tlsConf := &tls.Config{ServerName: cfg.Host, RootCAs: m.RootCAs, MinVersion: tls.VersionTLS12}

	dialer := &net.Dialer{Deadline: deadline}
	var conn net.Conn
	var err error
	if cfg.Security == "tls" {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: tlsConf}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("connecting to %s: %w", addr, err)
	}
	_ = conn.SetDeadline(deadline)
	c, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("SMTP greeting from %s: %w", addr, err)
	}
	defer c.Close()

	if cfg.Security == "" || cfg.Security == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("%s does not offer STARTTLS (set security to tls or none)", addr)
		}
		if err := c.StartTLS(tlsConf); err != nil {
			return fmt.Errorf("STARTTLS with %s: %w", addr, err)
		}
	}
	if cfg.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)); err != nil {
			return fmt.Errorf("SMTP authentication: %w", err)
		}
	}
	from, _ := mail.ParseAddress(cfg.From)
	if err := c.Mail(from.Address); err != nil {
		return fmt.Errorf("SMTP MAIL FROM: %w", err)
	}
	if err := c.Rcpt(to); err != nil {
		return fmt.Errorf("SMTP RCPT TO: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("SMTP DATA: %w", err)
	}
	msg := "From: " + from.String() + "\r\n" +
		"To: " + to + "\r\n" +
		"Subject: " + mime.QEncoding.Encode("utf-8", subject) + "\r\n" +
		"Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"Content-Transfer-Encoding: 8bit\r\n\r\n" +
		strings.ReplaceAll(body, "\n", "\r\n")
	if _, err := w.Write([]byte(msg)); err != nil {
		return fmt.Errorf("SMTP DATA: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("SMTP server rejected the message: %w", err)
	}
	return c.Quit()
}
