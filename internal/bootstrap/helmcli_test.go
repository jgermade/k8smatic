package bootstrap

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/jgermade/k8smatic/internal/helmcli"
)

func TestInitHelmCLI(t *testing.T) {
	const want = "install the helm CLI " + helmcli.Version + " (sha256 verified)"
	// helm state: marker, `command -v helm`, its version, whether /usr/local/bin/helm exists.
	state := func(marker, path, version string, ours bool) string {
		p := ""
		if ours {
			p = "present\n"
		}
		return marker + "\n--k8smatic-helm--\n" + path + "\n--k8smatic-helm--\n" + version + "\n--k8smatic-helm--\n" + p
	}
	cases := []struct {
		name    string
		helm    string
		opt     bool
		install bool
		says    string
	}{
		{"not asked", state("", "", "", false), false, false, ""},
		{"asked, none there", state("", "", "", false), true, true, ""},
		{"asked, someone else's in /usr/local/bin", state("", helmcli.BinaryPath, "v3.19.0+g3d8990f", true), true, false,
			"helm v3.19.0+g3d8990f is already installed at /usr/local/bin/helm (not by k8smatic)"},
		{"asked, a package manager's helm elsewhere", state("", "/usr/bin/helm", "v3.17.1", false), true, false,
			"at /usr/bin/helm (not by k8smatic)"},
		{"asked, a snap", state("", "/snap/bin/helm", "", false), true, false, "of unknown version is already installed at /snap/bin/helm"},
		{"ours, current", state(helmcli.Version, helmcli.BinaryPath, helmcli.Version, true), false, false, ""},
		{"ours, older: kept updated", state("v4.0.0", helmcli.BinaryPath, "v4.0.0", true), false, true, ""},
		{"ours, deleted by hand", state(helmcli.Version, "", "", false), true, true, ""},
		{"ours, shadowed", state(helmcli.Version, "/opt/bin/helm", "v3", true), false, false, "comes before"},
	}
	for _, c := range cases {
		h := newFakeHost()
		h.state = upToDate()
		h.helm = c.helm
		var out bytes.Buffer
		o := opts()
		o.HelmCLI, o.Out = c.opt, &out
		res, err := Init(context.Background(), h, o)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got := strings.Contains(strings.Join(res.Steps, "|"), want)
		if got != c.install {
			t.Errorf("%s: steps %q", c.name, res.Steps)
		}
		if c.says != "" && !strings.Contains(out.String(), c.says) {
			t.Errorf("%s: output %s", c.name, out.String())
		}
		if got {
			a, _ := helmcli.For("x86_64")
			if !h.ran(a.URL, a.SHA256, "sha256sum -c", helmcli.MarkerPath) {
				t.Errorf("%s: helm not verified against the pinned checksum", c.name)
			}
			if h.ran("systemctl restart") {
				t.Errorf("%s: installing helm must not restart k3s", c.name)
			}
		}
	}
}

func TestUninstallHelmCLI(t *testing.T) {
	h := newFakeHost()
	h.state = upToDate()
	h.helm = helmcli.Version + "\n--k8smatic-helm--\n" + helmcli.BinaryPath + "\n--k8smatic-helm--\n\n--k8smatic-helm--\npresent\n"
	done, err := Uninstall(context.Background(), h, UninstallOptions{})
	if err != nil || len(done) != 1 || !h.ran("rm -f "+helmcli.BinaryPath+" "+helmcli.MarkerPath) {
		t.Errorf("ours: %q %v", done, err)
	}

	h = newFakeHost()
	h.state = upToDate()
	h.helm = "\n--k8smatic-helm--\n/usr/bin/helm\n--k8smatic-helm--\nv3.17.1\n--k8smatic-helm--\n"
	if done, err := Uninstall(context.Background(), h, UninstallOptions{}); err != nil || len(done) != 0 {
		t.Errorf("someone else's helm: %q %v", done, err)
	}
}

func TestHelmCLIArtifact(t *testing.T) {
	for arch, member := range map[string]string{"x86_64": "linux-amd64/helm", "aarch64": "linux-arm64/helm", "armv7l": "linux-arm/helm"} {
		a, err := helmcli.For(arch)
		if err != nil || a.Member != member || len(a.SHA256) != 64 || !strings.HasPrefix(a.URL, "https://get.helm.sh/helm-"+helmcli.Version) {
			t.Errorf("%s: %+v %v", arch, a, err)
		}
	}
	if _, err := helmcli.For("riscv64"); err == nil {
		t.Error("unknown architecture accepted")
	}
}
