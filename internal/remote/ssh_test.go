package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// testServer is an in-process SSH server answering exec requests from a table.
type testServer struct {
	addr     string
	hostKey  ssh.Signer
	commands map[string]Result
}

func newKey(t *testing.T) (ssh.Signer, []byte) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return signer, pem.EncodeToMemory(block)
}

func startServer(t *testing.T, clientKey ssh.PublicKey, commands map[string]Result) *testServer {
	t.Helper()
	hostKey, _ := newKey(t)
	conf := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if string(key.Marshal()) == string(clientKey.Marshal()) {
				return nil, nil
			}
			return nil, os.ErrPermission
		},
	}
	conf.AddHostKey(hostKey)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	srv := &testServer{addr: ln.Addr().String(), hostKey: hostKey, commands: commands}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go srv.serve(conn, conf)
		}
	}()
	return srv
}

func (s *testServer) serve(conn net.Conn, conf *ssh.ServerConfig) {
	_, chans, reqs, err := ssh.NewServerConn(conn, conf)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		ch, requests, err := nc.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer ch.Close()
			for req := range requests {
				if req.Type != "exec" {
					req.Reply(false, nil)
					continue
				}
				n := binary.BigEndian.Uint32(req.Payload[:4])
				cmd := string(req.Payload[4 : 4+n])
				req.Reply(true, nil)
				if cmd == "sleep" {
					time.Sleep(5 * time.Second)
				}
				if cmd == "cat" {
					data, _ := io.ReadAll(ch)
					ch.Write(data)
					ch.SendRequest("exit-status", false, make([]byte, 4))
					return
				}
				res, ok := s.commands[cmd]
				if !ok {
					res = Result{Stderr: "not found: " + cmd, ExitCode: 127}
				}
				ch.Write([]byte(res.Stdout))
				ch.Stderr().Write([]byte(res.Stderr))
				status := make([]byte, 4)
				binary.BigEndian.PutUint32(status, uint32(res.ExitCode))
				ch.SendRequest("exit-status", false, status)
				return
			}
		}()
	}
}

// fixture writes a client key and a known_hosts file, and returns a config.
func fixture(t *testing.T, commands map[string]Result) (SSHConfig, *testServer) {
	t.Helper()
	t.Setenv("SSH_AUTH_SOCK", "")
	dir := t.TempDir()
	clientKey, clientPEM := newKey(t)
	keyFile := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(keyFile, clientPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	srv := startServer(t, clientKey.PublicKey(), commands)
	host, port, _ := net.SplitHostPort(srv.addr)
	p, _ := strconv.Atoi(port)
	known := filepath.Join(dir, "known_hosts")
	line := knownhosts.Line([]string{knownhosts.Normalize(srv.addr)}, srv.hostKey.PublicKey())
	if err := os.WriteFile(known, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return SSHConfig{Host: host, Port: p, User: "root", IdentityFiles: []string{keyFile}, KnownHostsFile: known, Timeout: 5 * time.Second}, srv
}

func TestSSHRun(t *testing.T) {
	cfg, _ := fixture(t, map[string]Result{
		"uname -m": {Stdout: "x86_64\n"},
		"false":    {Stderr: "nope", ExitCode: 1},
	})
	ctx := context.Background()
	s, err := DialSSH(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	res, err := s.Run(ctx, "uname -m")
	if err != nil || res.Stdout != "x86_64\n" || !res.OK() {
		t.Fatalf("uname -m = %+v, %v", res, err)
	}
	res, err = s.Run(ctx, "false")
	if err != nil {
		t.Fatalf("non-zero exit must not be an error: %v", err)
	}
	if res.ExitCode != 1 || res.Stderr != "nope" || res.OK() {
		t.Fatalf("false = %+v", res)
	}
}

func TestSSHRunInput(t *testing.T) {
	cfg, _ := fixture(t, nil)
	s, err := DialSSH(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	res, err := s.RunInput(context.Background(), "cat", []byte("line 1\nK8SMATIC_EOF\n"))
	if err != nil || res.Stdout != "line 1\nK8SMATIC_EOF\n" {
		t.Fatalf("RunInput = %+v, %v", res, err)
	}
}

func TestSSHRunCancel(t *testing.T) {
	cfg, _ := fixture(t, map[string]Result{})
	s, err := DialSSH(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := s.Run(ctx, "sleep"); err == nil {
		t.Fatal("expected a context error")
	}
}

func TestSSHUnknownHostRefused(t *testing.T) {
	cfg, _ := fixture(t, nil)
	empty := filepath.Join(t.TempDir(), "known_hosts")
	os.WriteFile(empty, nil, 0o600)
	cfg.KnownHostsFile = empty
	_, err := DialSSH(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), "not in known_hosts") {
		t.Fatalf("err = %v", err)
	}
}

func TestSSHHostKeyMismatch(t *testing.T) {
	cfg, srv := fixture(t, nil)
	other, _ := newKey(t)
	line := knownhosts.Line([]string{knownhosts.Normalize(srv.addr)}, other.PublicKey())
	os.WriteFile(cfg.KnownHostsFile, []byte(line+"\n"), 0o600)
	_, err := DialSSH(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), "MISMATCH") {
		t.Fatalf("err = %v", err)
	}
}

func TestSSHWrongKeyRejected(t *testing.T) {
	cfg, _ := fixture(t, nil)
	_, otherPEM := newKey(t)
	os.WriteFile(cfg.IdentityFiles[0], otherPEM, 0o600)
	if _, err := DialSSH(context.Background(), cfg); err == nil {
		t.Fatal("expected authentication failure")
	}
}

func TestSSHMissingIdentityFile(t *testing.T) {
	cfg, _ := fixture(t, nil)
	cfg.IdentityFiles = []string{filepath.Join(t.TempDir(), "missing")}
	if _, err := DialSSH(context.Background(), cfg); err == nil {
		t.Fatal("expected an error for an explicit missing identity file")
	}
}

func TestParseTarget(t *testing.T) {
	tests := []struct {
		in         string
		user, host string
		port       int
		wantErr    bool
	}{
		{"vps.example.com", "root", "vps.example.com", 22, false},
		{"admin@10.0.0.5", "admin", "10.0.0.5", 22, false},
		{"admin@10.0.0.5:2222", "admin", "10.0.0.5", 2222, false},
		{"[2001:db8::1]:2222", "root", "2001:db8::1", 2222, false},
		{"2001:db8::1", "root", "2001:db8::1", 22, false},
		{"@host", "", "", 0, true},
		{"host:99999", "", "", 0, true},
		{"", "", "", 0, true},
	}
	for _, tt := range tests {
		cfg, err := ParseTarget(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("ParseTarget(%q) err = %v", tt.in, err)
			continue
		}
		if !tt.wantErr && (cfg.User != tt.user || cfg.Host != tt.host || cfg.Port != tt.port) {
			t.Errorf("ParseTarget(%q) = %+v", tt.in, cfg)
		}
	}
}
