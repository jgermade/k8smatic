package k3s

import (
	"reflect"
	"strings"
	"testing"
)

// upstreamUnit is shaped like the unit written by the official install
// script: single-quoted arguments on continuation lines.
const upstreamUnit = `[Unit]
Description=Lightweight Kubernetes

[Service]
Type=notify
EnvironmentFile=-/etc/systemd/system/k3s.service.env
ExecStartPre=-/sbin/modprobe br_netfilter
ExecStart=/usr/local/bin/k3s \
    server \
	'--disable' \
	'servicelb' \
	'--tls-san=k3s.lan' \
	'--node-label' 'zone=a' \
	'--node-label' 'disk=ssd' \
	'--token' 'S3cret' \
	'--disable-network-policy' \
`

func TestServerFlags(t *testing.T) {
	flags, err := ServerFlags(upstreamUnit)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"disable":                "servicelb",
		"tls-san":                "k3s.lan",
		"node-label":             []any{"zone=a", "disk=ssd"},
		"token":                  "S3cret",
		"disable-network-policy": true,
	}
	if !reflect.DeepEqual(flags, want) {
		t.Errorf("flags = %#v", flags)
	}

	if f, err := ServerFlags(SystemdUnit); err != nil || len(f) != 0 {
		t.Errorf("k8smatic's unit: %v %v", f, err)
	}
	for _, bad := range []string{
		"ExecStart=/usr/local/bin/k3s agent --server https://x:6443\n",
		"ExecStart=/usr/local/bin/k3s server -v 3\n",
		"ExecStart=/usr/local/bin/k3s server '--disable\n",
	} {
		if _, err := ServerFlags(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestAdopt(t *testing.T) {
	config := "write-kubeconfig-mode: \"0644\"\ncluster-cidr: 10.50.0.0/16\ndisable: [metrics-server]\ntls-san: [\"a.example, b.example\"]\n"
	a, err := Adopt(config, upstreamUnit)
	if err != nil {
		t.Fatal(err)
	}
	if got := a.Kept["disable"]; !reflect.DeepEqual(got, []any{"metrics-server", "servicelb"}) {
		t.Errorf("disable = %#v (lists from the config and the unit are joined)", got)
	}
	if _, ok := a.Kept["write-kubeconfig-mode"]; ok {
		t.Error("managed keys must not be kept verbatim")
	}
	if !reflect.DeepEqual(a.TLSSANs, []string{"a.example", "b.example", "k3s.lan"}) {
		t.Errorf("tls-san = %q", a.TLSSANs)
	}
	if !a.KeepsTraefik() {
		t.Error("traefik is not disabled")
	}
	summary := strings.Join(a.Summary(), "\n")
	if strings.Contains(summary, "S3cret") || !strings.Contains(summary, "token: (hidden)") ||
		!strings.Contains(summary, `cluster-cidr: "10.50.0.0/16"`) {
		t.Errorf("summary:\n%s", summary)
	}

	// What k8smatic writes reads back as the same settings.
	cfg := Config{TLSSANs: a.TLSSANs, Adopted: &a}.ConfigYAML()
	if !strings.Contains(cfg, AdoptedMarker) || strings.Contains(cfg, "- traefik") {
		t.Errorf("config:\n%s", cfg)
	}
	again, err := Adopt(cfg, SystemdUnit)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again, a) {
		t.Errorf("round trip:\n%#v\n%#v", again, a)
	}

	b, _ := Adopt("disable: traefik,servicelb\nwrite-kubeconfig: /root/k.yaml\n", "")
	if b.KeepsTraefik() || b.KubeconfigPath() != "/root/k.yaml" {
		t.Errorf("traefik %v, kubeconfig %s", b.KeepsTraefik(), b.KubeconfigPath())
	}
	if _, err := Adopt("{{nope", ""); err == nil {
		t.Error("invalid YAML accepted")
	}
}

func TestCheckUpgrade(t *testing.T) {
	cases := []struct {
		from, to string
		ok       bool
	}{
		{"v1.36.2", "v1.37.3+k3s1", true},
		{"v1.37.1+k3s1", "v1.37.3+k3s1", true},
		{"v1.35.0", "v1.37.3+k3s1", false},
		{"v1.38.0", "v1.37.3+k3s1", false},
		{"garbage", "v1.37.3+k3s1", false},
	}
	for _, c := range cases {
		if err := CheckUpgrade(c.from, c.to); (err == nil) != c.ok {
			t.Errorf("%s → %s: %v", c.from, c.to, err)
		}
	}
	if v, ok := ParseVersion("k3s version v1.36.2+k3s1 (abcdef)\n"); !ok || v != (Version{1, 36, 2}) {
		t.Errorf("parse = %v %v", v, ok)
	}
}
