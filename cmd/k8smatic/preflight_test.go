package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jgermade/k8smatic/internal/remote"
)

type fakeConn struct {
	stdout string
	closed bool
}

func (f *fakeConn) Run(context.Context, string) (remote.Result, error) {
	return remote.Result{Stdout: f.stdout}, nil
}
func (f *fakeConn) RunInput(context.Context, string, []byte) (remote.Result, error) {
	return remote.Result{Stdout: f.stdout}, nil
}
func (f *fakeConn) Close() error { f.closed = true; return nil }

const readyHost = "sudo=root\nos_id=debian\nos_name=Debian 13\narch=aarch64\ninit=systemd\ncgroup_fs=cgroup2fs\n" +
	"mem_kib=4000000\ncpus=4\ndisk_avail_kib=50000000\ntcp_listen=22\nudp_listen=\n" +
	"iface=eth0\nmtu=1500\nnameservers=9.9.9.9\nresolve=ok\ndownloader=curl\nreach=ok\nntp_sync=yes\n"

func withDial(t *testing.T, conn *fakeConn, err error) *remote.SSHConfig {
	t.Helper()
	var got remote.SSHConfig
	orig := dial
	dial = func(_ context.Context, cfg remote.SSHConfig) (runner, error) {
		got = cfg
		if err != nil {
			return nil, err
		}
		return conn, nil
	}
	t.Cleanup(func() { dial = orig })
	return &got
}

func preflightCmd(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), append([]string{"preflight"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestPreflightReady(t *testing.T) {
	conn := &fakeConn{stdout: readyHost}
	cfg := withDial(t, conn, nil)
	code, out, errOut := preflightCmd("-i", "/k1", "-i", "/k2", "--known-hosts", "/kh", "admin@vps:2222")
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s, stdout = %s", code, errOut, out)
	}
	if cfg.User != "admin" || cfg.Host != "vps" || cfg.Port != 2222 ||
		strings.Join(cfg.IdentityFiles, ",") != "/k1,/k2" || cfg.KnownHostsFile != "/kh" {
		t.Errorf("config = %+v", *cfg)
	}
	if !strings.Contains(out, "PASS  arch") || !strings.Contains(out, "0 failed") {
		t.Errorf("stdout = %s", out)
	}
	if !conn.closed {
		t.Error("connection not closed")
	}
}

func TestPreflightNotReady(t *testing.T) {
	withDial(t, &fakeConn{stdout: strings.Replace(readyHost, "tcp_listen=22", "tcp_listen=22 80", 1)}, nil)
	code, out, _ := preflightCmd("vps")
	if code != 1 || !strings.Contains(out, "FAIL  ports") || !strings.Contains(out, "↳") {
		t.Fatalf("code = %d, stdout = %s", code, out)
	}
}

func TestPreflightJSON(t *testing.T) {
	withDial(t, &fakeConn{stdout: readyHost}, nil)
	code, out, _ := preflightCmd("--json", "vps")
	var got struct {
		Host     string `json:"host"`
		Failed   bool   `json:"failed"`
		Findings []struct {
			Check, Status string
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != 0 {
		t.Fatalf("code = %d, err = %v, out = %s", code, err, out)
	}
	if got.Host != "vps" || got.Failed || len(got.Findings) == 0 {
		t.Errorf("json = %+v", got)
	}
}

func TestPreflightDialError(t *testing.T) {
	withDial(t, nil, errors.New("host key of vps:22 is not in known_hosts"))
	code, _, errOut := preflightCmd("vps")
	if code != 1 || !strings.Contains(errOut, "known_hosts") {
		t.Fatalf("code = %d, stderr = %s", code, errOut)
	}
}

func TestPreflightUsage(t *testing.T) {
	withDial(t, &fakeConn{}, nil)
	if code, _, _ := preflightCmd(); code != 2 {
		t.Errorf("no target: code = %d", code)
	}
	if code, _, _ := preflightCmd("a", "b"); code != 2 {
		t.Errorf("two targets: code = %d", code)
	}
	if code, _, _ := preflightCmd("host:0"); code != 2 {
		t.Errorf("bad port: code = %d", code)
	}
	if code, _, errOut := preflightCmd("-h"); code != 0 || !strings.Contains(errOut, "Read-only") {
		t.Errorf("-h: code = %d", code)
	}
}
