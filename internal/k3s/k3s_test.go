package k3s

import (
	"strings"
	"testing"
)

func TestDefaultVersionIsPinned(t *testing.T) {
	r, err := Lookup(DefaultVersion)
	if err != nil {
		t.Fatal(err)
	}
	for arch := range assetNames {
		a, err := r.Artifact(arch)
		if err != nil {
			t.Fatalf("%s: %v", arch, err)
		}
		if len(a.SHA256) != 64 {
			t.Errorf("%s: bad sha256 %q", arch, a.SHA256)
		}
	}
}

func TestArtifact(t *testing.T) {
	r, _ := Lookup("v1.37.3+k3s1")
	a, err := r.Artifact("aarch64")
	if err != nil {
		t.Fatal(err)
	}
	want := "https://github.com/k3s-io/k3s/releases/download/v1.37.3+k3s1/k3s-arm64"
	if a.URL != want {
		t.Errorf("URL = %s, want %s", a.URL, want)
	}
	if _, err := r.Artifact("s390x"); err == nil {
		t.Error("s390x has no pinned checksum and must be refused")
	}
	if _, err := Lookup("v0.0.1+k3s1"); err == nil || !strings.Contains(err.Error(), DefaultVersion) {
		t.Errorf("unknown version error = %v", err)
	}
}

func TestConfigYAML(t *testing.T) {
	got := Config{TLSSANs: []string{"vps.example.com", "203.0.113.7"}, ResolvConf: ResolvConfPath}.ConfigYAML()
	for _, want := range []string{
		"write-kubeconfig-mode: \"0600\"\n",
		"disable:\n  - traefik\n",
		"tls-san:\n  - \"vps.example.com\"\n  - \"203.0.113.7\"\n",
		"resolv-conf: \"/etc/rancher/k3s/resolv.conf\"\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("config.yaml missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(Config{}.ConfigYAML(), "tls-san") || strings.Contains(Config{}.ConfigYAML(), "resolv-conf") {
		t.Error("empty fields must be omitted")
	}
	// Quoting keeps a hostile value inside its string.
	if got := (Config{TLSSANs: []string{"a\"\nevil: true"}}).ConfigYAML(); strings.Contains(got, "\nevil: true") {
		t.Errorf("value escaped its quotes:\n%s", got)
	}
}

func TestResolvConf(t *testing.T) {
	got := ResolvConf([]string{"1.1.1.1", "9.9.9.9"})
	if !strings.HasSuffix(got, "nameserver 1.1.1.1\nnameserver 9.9.9.9\n") {
		t.Errorf("resolv.conf = %q", got)
	}
}

const k3sYAML = `apiVersion: v1
clusters:
- cluster:
    certificate-authority-data: LS0tQ0E=
    server: https://127.0.0.1:6443
  name: default
contexts:
- context:
    cluster: default
    user: default
  name: default
current-context: default
kind: Config
preferences: {}
users:
- name: default
  user:
    client-certificate-data: LS0tQ0VSVA==
    client-key-data: LS0tS0VZ
`

func TestRewriteKubeconfig(t *testing.T) {
	got, err := RewriteKubeconfig(k3sYAML, "203.0.113.7", "vps")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"    server: https://203.0.113.7:6443\n",
		"  name: vps\n",
		"    cluster: vps\n    user: vps\n",
		"current-context: vps\n",
		"- name: vps\n  user:\n",
		"client-key-data: LS0tS0VZ\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "default") || strings.Contains(got, "127.0.0.1") {
		t.Errorf("leftover default/localhost:\n%s", got)
	}

	v6, _ := RewriteKubeconfig(k3sYAML, "2001:db8::1", "vps")
	if !strings.Contains(v6, "server: https://[2001:db8::1]:6443") {
		t.Errorf("IPv6 server not bracketed:\n%s", v6)
	}
	if _, err := RewriteKubeconfig("kind: Config\n", "h", "vps"); err == nil {
		t.Error("unknown layout must fail")
	}
	if _, err := RewriteKubeconfig(k3sYAML, "h", "bad name"); err == nil {
		t.Error("invalid name must fail")
	}
}
