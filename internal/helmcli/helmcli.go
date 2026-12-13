// Package helmcli knows how k8smatic installs the optional helm command line
// tool on a host, for people who also want to use Helm by hand. k8smatic
// itself never runs it: it embeds the Helm SDK. The CLI is pinned to the same
// version as that SDK, with checksums compiled in, like k3s.
package helmcli

import (
	"fmt"
	"net/url"
)

// Version is the helm CLI k8smatic installs: the version of the Helm SDK in
// go.mod, so both write releases the same way.
const Version = "v4.3.3"

// sha256 of the release tarballs, from get.helm.sh's .sha256sum files when the
// version was pinned. Keys are `uname -m`.
var tarballs = map[string]struct{ asset, sha256 string }{
	"x86_64":  {"helm-" + Version + "-linux-amd64.tar.gz", "6cdf79e68da335e67f615c89c9ff090ff4733dbfef5ee8fd5f93ffbdd7460656"},
	"aarch64": {"helm-" + Version + "-linux-arm64.tar.gz", "4df87b2eb63600185b960efb3eb16524e4cc50a0165555943639fae4ca462637"},
	"armv7l":  {"helm-" + Version + "-linux-arm.tar.gz", "747d3a201387f067c263c4a1f4262215fb4484434c39fe83f148dfe318776c7b"},
}

// Paths on the host.
const (
	BinaryPath = "/usr/local/bin/helm"
	// MarkerPath records that k8smatic installed the CLI (and which version),
	// so it only ever updates or removes a helm it installed.
	MarkerPath = "/var/lib/k8smatic/helm-cli"
)

// Artifact is the tarball to download for one architecture, and the path of
// the binary inside it.
type Artifact struct {
	URL, SHA256, Member string
}

// For returns the artifact for arch (`uname -m`).
func For(arch string) (Artifact, error) {
	t, ok := tarballs[arch]
	if !ok {
		return Artifact{}, fmt.Errorf("helm %s has no build for architecture %q", Version, arch)
	}
	dir := map[string]string{"x86_64": "linux-amd64", "aarch64": "linux-arm64", "armv7l": "linux-arm"}[arch]
	return Artifact{
		URL:    "https://get.helm.sh/" + url.PathEscape(t.asset),
		SHA256: t.sha256,
		Member: dir + "/helm",
	}, nil
}
