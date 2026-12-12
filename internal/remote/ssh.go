package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

// SSHConfig describes how to reach a host over SSH.
type SSHConfig struct {
	Host string
	Port int    // default 22
	User string // default "root"

	// IdentityFiles are private keys to try. When empty, the usual defaults in
	// ~/.ssh are tried. Keys from ssh-agent (SSH_AUTH_SOCK) are always tried
	// first.
	IdentityFiles []string

	// KnownHostsFile verifies the host key; default ~/.ssh/known_hosts. Hosts
	// that are not listed are refused: verify them once with ssh first.
	KnownHostsFile string

	Timeout time.Duration // dial and handshake timeout; default 15s
}

// ParseTarget splits "[user@]host[:port]" into an SSHConfig.
func ParseTarget(target string) (SSHConfig, error) {
	cfg := SSHConfig{User: "root", Port: 22}
	if at := strings.LastIndex(target, "@"); at >= 0 {
		cfg.User, target = target[:at], target[at+1:]
		if cfg.User == "" {
			return cfg, errors.New("empty user in target")
		}
	}
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		// No port: accept a bare host or a bracketed IPv6 address.
		host = strings.TrimSuffix(strings.TrimPrefix(target, "["), "]")
		port = ""
	}
	if host == "" {
		return cfg, errors.New("empty host in target")
	}
	cfg.Host = host
	if port != "" {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return cfg, fmt.Errorf("invalid port %q", port)
		}
		cfg.Port = p
	}
	return cfg, nil
}

// SSH is a Runner backed by one SSH connection; each Run opens a session.
type SSH struct {
	client *ssh.Client
	agent  net.Conn
}

// DialSSH connects and authenticates to the host described by cfg.
func DialSSH(ctx context.Context, cfg SSHConfig) (*SSH, error) {
	if cfg.Port == 0 {
		cfg.Port = 22
	}
	if cfg.User == "" {
		cfg.User = "root"
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 15 * time.Second
	}
	home, _ := os.UserHomeDir()
	if cfg.KnownHostsFile == "" {
		cfg.KnownHostsFile = filepath.Join(home, ".ssh", "known_hosts")
	}
	hostKeys, err := knownhosts.New(cfg.KnownHostsFile)
	if err != nil {
		return nil, fmt.Errorf("reading known hosts %s: %w", cfg.KnownHostsFile, err)
	}

	s := &SSH{}
	var auth []ssh.AuthMethod
	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		if conn, err := net.Dial("unix", sock); err == nil {
			s.agent = conn
			auth = append(auth, ssh.PublicKeysCallback(agent.NewClient(conn).Signers))
		}
	}
	files := cfg.IdentityFiles
	explicit := len(files) > 0
	if !explicit {
		for _, name := range []string{"id_ed25519", "id_ecdsa", "id_rsa"} {
			files = append(files, filepath.Join(home, ".ssh", name))
		}
	}
	var signers []ssh.Signer
	for _, f := range files {
		signer, err := loadKey(f)
		if err != nil {
			if explicit {
				s.closeAgent()
				return nil, err
			}
			continue // a missing or encrypted default key is not fatal
		}
		signers = append(signers, signer)
	}
	if len(signers) > 0 {
		auth = append(auth, ssh.PublicKeys(signers...))
	}
	if len(auth) == 0 {
		return nil, errors.New("no SSH credentials: start ssh-agent or pass an identity file")
	}

	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	conf := &ssh.ClientConfig{
		User:            cfg.User,
		Auth:            auth,
		HostKeyCallback: hostKeyCallback(hostKeys, addr),
		Timeout:         cfg.Timeout,
	}
	dialer := net.Dialer{Timeout: cfg.Timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		s.closeAgent()
		return nil, fmt.Errorf("connecting to %s: %w", addr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(cfg.Timeout))
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, conf)
	if err != nil {
		conn.Close()
		s.closeAgent()
		return nil, fmt.Errorf("SSH handshake with %s: %w", addr, err)
	}
	_ = conn.SetDeadline(time.Time{})
	s.client = ssh.NewClient(c, chans, reqs)
	return s, nil
}

func loadKey(path string) (ssh.Signer, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading identity file: %w", err)
	}
	signer, err := ssh.ParsePrivateKey(data)
	var missing *ssh.PassphraseMissingError
	if errors.As(err, &missing) {
		return nil, fmt.Errorf("identity file %s is encrypted: add it to ssh-agent", path)
	}
	if err != nil {
		return nil, fmt.Errorf("parsing identity file %s: %w", path, err)
	}
	return signer, nil
}

// hostKeyCallback wraps knownhosts with an actionable message for unknown hosts.
func hostKeyCallback(cb ssh.HostKeyCallback, addr string) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := cb(hostname, remote, key)
		var kerr *knownhosts.KeyError
		if errors.As(err, &kerr) {
			if len(kerr.Want) == 0 {
				return fmt.Errorf("host key of %s is not in known_hosts: verify it by connecting once with ssh", addr)
			}
			return fmt.Errorf("HOST KEY MISMATCH for %s: the key differs from known_hosts (possible man-in-the-middle)", addr)
		}
		return err
	}
}

// Run executes cmd in a new session. Cancelling ctx closes the session.
func (s *SSH) Run(ctx context.Context, cmd string) (Result, error) {
	return s.RunInput(ctx, cmd, nil)
}

// RunInput executes cmd with input on its stdin.
func (s *SSH) RunInput(ctx context.Context, cmd string, input []byte) (Result, error) {
	sess, err := s.client.NewSession()
	if err != nil {
		return Result{}, fmt.Errorf("opening SSH session: %w", err)
	}
	defer sess.Close()
	var stdout, stderr bytes.Buffer
	sess.Stdout, sess.Stderr = &stdout, &stderr
	if input != nil {
		sess.Stdin = bytes.NewReader(input)
	}

	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case <-ctx.Done():
		_ = sess.Close()
		return Result{}, ctx.Err()
	case err = <-done:
	}
	res := Result{Stdout: stdout.String(), Stderr: stderr.String()}
	var exit *ssh.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		res.ExitCode = exit.ExitStatus()
	default:
		return res, fmt.Errorf("running remote command: %w", err)
	}
	return res, nil
}

// Close closes the connection.
func (s *SSH) Close() error {
	s.closeAgent()
	return s.client.Close()
}

func (s *SSH) closeAgent() {
	if s.agent != nil {
		s.agent.Close()
		s.agent = nil
	}
}
