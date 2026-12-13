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
	cases := []struct {
		name    string
		helm    string // marker, separator, presence
		opt     bool
		install bool
		says    string
	}{
		{"not asked", "--k8smatic-helm--\n", false, false, ""},
		{"asked, none there", "--k8smatic-helm--\n", true, true, ""},
		{"asked, someone else's helm", "--k8smatic-helm--\npresent\n", true, false, "did not install"},
		{"ours, current", helmcli.Version + "\n--k8smatic-helm--\npresent\n", false, false, ""},
		{"ours, older: kept updated", "v4.0.0\n--k8smatic-helm--\npresent\n", false, true, ""},
		{"ours, deleted by hand", helmcli.Version + "\n--k8smatic-helm--\n", true, true, ""},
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
	h.helm = helmcli.Version + "\n--k8smatic-helm--\npresent\n"
	done, err := Uninstall(context.Background(), h, UninstallOptions{})
	if err != nil || len(done) != 1 || !h.ran("rm -f "+helmcli.BinaryPath+" "+helmcli.MarkerPath) {
		t.Errorf("ours: %q %v", done, err)
	}

	h = newFakeHost()
	h.state = upToDate()
	h.helm = "--k8smatic-helm--\npresent\n"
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
