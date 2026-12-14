// Package k3s knows how k8smatic installs k3s: pinned releases with their
// checksums, the files written to the host, and the kubeconfig k3s produces.
package k3s

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// Release is a k3s version k8smatic can install, with the sha256 of the
// binary for every supported architecture (as reported by `uname -m`).
type Release struct {
	Version string
	SHA256  map[string]string
}

// DefaultVersion is installed when no version is requested.
const DefaultVersion = "v1.37.3+k3s1"

// releases are pinned so the checksum comes from k8smatic, not from the same
// server as the binary. Values from the release's sha256sum-<arch>.txt files.
var releases = map[string]Release{
	"v1.37.3+k3s1": {
		Version: "v1.37.3+k3s1",
		SHA256: map[string]string{
			"x86_64":  "08ff1663d3e1aa392785c3d8928a33b296ccb6753037e00b490ce35a9810ec3c",
			"aarch64": "7bbdc4f00188922273a26ab6309a9faa5ae197bd9665a2c30f9449a51693af84",
			"armv7l":  "ee9e2f3d8f9dbb854e69454043c83074978e976926eb8228122686911e9f22e5",
		},
	},
}

// assetNames maps `uname -m` to the release asset name.
var assetNames = map[string]string{
	"x86_64":  "k3s",
	"aarch64": "k3s-arm64",
	"armv7l":  "k3s-armhf",
}

// Lookup returns a pinned release.
func Lookup(version string) (Release, error) {
	r, ok := releases[version]
	if !ok {
		return Release{}, fmt.Errorf("k3s %s is not pinned in this k8smatic build (available: %s)",
			version, strings.Join(Versions(), ", "))
	}
	return r, nil
}

// Versions lists the pinned versions.
func Versions() []string {
	var v []string
	for k := range releases {
		v = append(v, k)
	}
	sort.Strings(v)
	return v
}

// Artifact is what to download for one architecture.
type Artifact struct {
	URL    string
	SHA256 string
}

// Artifact returns the download URL and checksum for arch (`uname -m`).
func (r Release) Artifact(arch string) (Artifact, error) {
	name, ok := assetNames[arch]
	sum := r.SHA256[arch]
	if !ok || sum == "" {
		return Artifact{}, fmt.Errorf("k3s %s has no binary for architecture %q", r.Version, arch)
	}
	return Artifact{
		URL:    "https://github.com/k3s-io/k3s/releases/download/" + url.PathEscape(r.Version) + "/" + name,
		SHA256: sum,
	}, nil
}

// Paths on the host.
const (
	BinaryPath     = "/usr/local/bin/k3s"
	ConfigPath     = "/etc/rancher/k3s/config.yaml"
	ResolvConfPath = "/etc/rancher/k3s/resolv.conf"
	UnitPath       = "/etc/systemd/system/k3s.service"
	KubeconfigPath = "/etc/rancher/k3s/k3s.yaml"
	// BackupDir keeps the config and unit of an adopted k3s as they were,
	// so uninstalling k8smatic can restore them.
	BackupDir = "/etc/rancher/k3s/k8smatic-backup"
)

// Config is the subset of k3s server settings k8smatic manages.
type Config struct {
	// TLSSANs are extra names/IPs for the API server certificate (the host
	// used to reach the cluster must be one of them).
	TLSSANs []string
	// ResolvConf points k3s at an upstream resolv.conf, to avoid CoreDNS
	// forwarding to a loopback resolver.
	ResolvConf string
	// Adopted, when set, keeps the settings of a k3s k8smatic adopted: the
	// bundled Traefik stays as it was instead of being disabled.
	Adopted *Adopted
}

// ManagedMarker starts every file k8smatic writes on the host; init uses it
// to tell a k3s it installed from one it did not.
const ManagedMarker = "# Managed by k8smatic"

// ConfigYAML renders /etc/rancher/k3s/config.yaml. Strings are JSON-quoted,
// which is valid YAML, so no YAML library is needed.
func (c Config) ConfigYAML() string {
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	var b strings.Builder
	b.WriteString(ManagedMarker + ": `k8smatic init` overwrites manual changes.\n")
	if c.Adopted != nil {
		b.WriteString(AdoptedMarker + "\n")
	}
	b.WriteString("write-kubeconfig-mode: \"0600\"\n")
	if c.Adopted == nil {
		b.WriteString("# Traefik is installed from the k8smatic stack file instead.\n")
		b.WriteString("disable:\n  - traefik\n")
	}
	if len(c.TLSSANs) > 0 {
		b.WriteString("tls-san:\n")
		for _, san := range c.TLSSANs {
			b.WriteString("  - " + q(san) + "\n")
		}
	}
	if c.ResolvConf != "" {
		b.WriteString("resolv-conf: " + q(c.ResolvConf) + "\n")
	}
	if c.Adopted != nil {
		keys := make([]string, 0, len(c.Adopted.Kept))
		for k := range c.Adopted.Kept {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.WriteString(q(k) + ": " + jsonValue(c.Adopted.Kept[k]) + "\n")
		}
	}
	return b.String()
}

// jsonValue renders v as JSON, which is also valid YAML.
func jsonValue(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return string(b)
}

// ResolvConf renders a resolv.conf listing the given nameservers.
func ResolvConf(nameservers []string) string {
	var b strings.Builder
	b.WriteString("# Managed by k8smatic: upstream DNS for CoreDNS.\n")
	for _, ns := range nameservers {
		b.WriteString("nameserver " + ns + "\n")
	}
	return b.String()
}

// SystemdUnit is the k3s service, modeled on the unit of the official install
// script. Settings live in ConfigPath, so the unit itself never changes.
const SystemdUnit = `# Managed by k8smatic.
[Unit]
Description=Lightweight Kubernetes (k3s, managed by k8smatic)
Documentation=https://k3s.io
Wants=network-online.target
After=network-online.target

[Install]
WantedBy=multi-user.target

[Service]
Type=notify
EnvironmentFile=-/etc/default/%N
EnvironmentFile=-/etc/sysconfig/%N
EnvironmentFile=-/etc/systemd/system/k3s.service.env
KillMode=process
Delegate=yes
User=root
LimitNOFILE=1048576
LimitNPROC=infinity
LimitCORE=infinity
TasksMax=infinity
TimeoutStartSec=0
Restart=always
RestartSec=5s
ExecStartPre=-/sbin/modprobe br_netfilter
ExecStartPre=-/sbin/modprobe overlay
ExecStart=/usr/local/bin/k3s server
`
