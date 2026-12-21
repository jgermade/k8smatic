#!/bin/sh
# Tests site/setup.sh without touching this machine: releases are served from
# file:// URLs, the k8smatic binary is a fake that records its arguments, and
# everything is installed under a temporary prefix.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SETUP="$ROOT/site/setup.sh"
W="$(mktemp -d)"
trap 'rm -rf "$W"' EXIT
case "$(uname -m)" in
  x86_64 | amd64) ARCH=amd64 ;;
  aarch64 | arm64) ARCH=arm64 ;;
  *) ARCH=armv7 ;;
esac

failures=0
check() { # DESCRIPTION COMMAND...
  desc="$1"
  shift
  if "$@"; then
    echo "ok   $desc"
  else
    echo "FAIL $desc"
    failures=$((failures + 1))
  fi
}

# release VERSION: publishes a fake release.
release() {
  mkdir -p "$W/dl/$1"
  cat >"$W/dl/$1/k8smatic-linux-$ARCH" <<EOF
#!/bin/sh
if [ "\$1" = version ]; then echo $1; exit 0; fi
echo "\$*" >>"$W/log"
EOF
  (cd "$W/dl/$1" && sha256sum "k8smatic-linux-$ARCH" >checksums.txt)
  printf '[{"tag_name": "%s", "prerelease": true}]\n' "$1" >"$W/releases.json"
}

# PATH without any helm this machine has (GitHub's runners ship one), so the
# helm CLI question is asked unless a test puts a helm on the PATH itself.
NOHELM_PATH=""
old_ifs=$IFS
IFS=:
for d in $PATH; do
  [ -x "$d/helm" ] || NOHELM_PATH="${NOHELM_PATH:+$NOHELM_PATH:}$d"
done
IFS=$old_ifs

setup() { # runs setup.sh with the test environment and extra VAR=value args
  env PATH="$NOHELM_PATH" K8SMATIC_DOWNLOAD_BASE="file://$W/dl" K8SMATIC_RELEASES_API="file://$W/releases.json" \
    K8SMATIC_PREFIX="$W/prefix" K8SMATIC_TTY="$W/no-tty" HOME="$W/home" "$@" dash "$SETUP" >"$W/out" 2>&1
}

fails() { if "$@"; then return 1; fi; }
logged() { grep -qx -- "$1" "$W/log"; }

release v0.0.1
: >"$W/log"

# Install, unattended, with a domain.
check "install succeeds" setup K8SMATIC_ACTION=install K8SMATIC_DOMAIN=k8s.example.com K8SMATIC_ACME_EMAIL=me@example.com K8SMATIC_YES=1 K8SMATIC_HELM_CLI=0
check "binary installed" test -x "$W/prefix/bin/k8smatic"
check "init adopts without asking with K8SMATIC_YES" logged "init --local --take-over-k3s --yes"
check "install gets the domain" logged "install --domain k8s.example.com --acme-email me@example.com"
check "install refused when installed" fails setup K8SMATIC_ACTION=install K8SMATIC_DOMAIN=none

# Without a terminal or variables, it stops instead of guessing.
check "no terminal, no action: refused" fails setup
check "it says how to run unattended" grep -q "K8SMATIC_" "$W/out"

# Update to a newer release.
release v0.0.2
: >"$W/log"
check "update succeeds" setup K8SMATIC_ACTION=update
check "updated binary" sh -c "[ \"\$('$W/prefix/bin/k8smatic' version)\" = v0.0.2 ]"
check "update re-runs init" logged "init --local"
check "update keeps the domain" logged "install"

# Reinstall keeping the domain, chosen from the menu on the terminal.
: >"$W/log"
printf '2\n' >"$W/tty"
check "menu reinstall (domain from variable)" setup K8SMATIC_TTY="$W/tty" K8SMATIC_DOMAIN=keep K8SMATIC_HELM_CLI=0
check "reinstall keeps the domain" logged "install"
check "menu shows the installed version" grep -q "k8smatic v0.0.2 is installed" "$W/out"

# A tampered binary is never installed.
echo tampered >>"$W/dl/v0.0.2/k8smatic-linux-$ARCH"
check "checksum mismatch refused" fails setup K8SMATIC_ACTION=reinstall K8SMATIC_DOMAIN=none K8SMATIC_HELM_CLI=0
check "the error names the mismatch" grep -q "checksum mismatch" "$W/out"
release v0.0.2

# Uninstall keeping data, then the binary is gone.
: >"$W/log"
check "uninstall succeeds" setup K8SMATIC_ACTION=uninstall K8SMATIC_KEEP_DATA=1 K8SMATIC_REMOVE_K3S=0
check "uninstall keeps data" logged "uninstall --local --keep-data"
check "binary removed" test ! -e "$W/prefix/bin/k8smatic"

# Fresh install without a domain, then uninstall removing k3s.
: >"$W/log"
check "install without a domain" setup K8SMATIC_ACTION=install K8SMATIC_DOMAIN=none K8SMATIC_YES=1 K8SMATIC_HELM_CLI=1
check "install uses the tunnel" logged "install --no-domain"
check "the helm CLI is asked for" logged "init --local --take-over-k3s --yes --helm-cli"
check "no terminal, no helm answer: refused" fails setup K8SMATIC_ACTION=reinstall K8SMATIC_DOMAIN=none
check "uninstall removing k3s" setup K8SMATIC_ACTION=uninstall K8SMATIC_KEEP_DATA=0 K8SMATIC_REMOVE_K3S=1
check "uninstall passes --remove-k3s" logged "uninstall --local --remove-k3s"

# A helm already on the PATH is never replaced, and nothing is asked about it.
mkdir -p "$W/otherbin"
printf '#!/bin/sh\necho v3.19.0\n' >"$W/otherbin/helm"
chmod +x "$W/otherbin/helm"
: >"$W/log"
check "install with an existing helm" setup PATH="$W/otherbin:$NOHELM_PATH" K8SMATIC_ACTION=install K8SMATIC_DOMAIN=none K8SMATIC_YES=1
check "no --helm-cli next to an existing helm" logged "init --local --take-over-k3s --yes"
check "it says helm stays" grep -q "helm v3.19.0 is already installed at $W/otherbin/helm" "$W/out"
setup K8SMATIC_ACTION=uninstall K8SMATIC_KEEP_DATA=0 K8SMATIC_REMOVE_K3S=0 || true

# A certificate source the cluster has: no email needed, the flag is passed.
: >"$W/log"
check "install with a Traefik resolver" setup K8SMATIC_ACTION=install K8SMATIC_DOMAIN=k8s.example.com K8SMATIC_TLS_CERTRESOLVER=letsencrypt K8SMATIC_YES=1 K8SMATIC_HELM_CLI=0
check "install gets the resolver, no email" logged "install --domain k8s.example.com --tls-certresolver=letsencrypt"
: >"$W/log"
check "reinstall keeping the domain with a Secret" setup K8SMATIC_ACTION=reinstall K8SMATIC_DOMAIN=keep K8SMATIC_TLS_SECRET=wild K8SMATIC_HELM_CLI=0
check "reinstall gets the Secret" logged "install --tls-secret=wild"
check "two certificate sources refused" fails setup K8SMATIC_ACTION=reinstall K8SMATIC_DOMAIN=keep K8SMATIC_TLS_SECRET=wild K8SMATIC_TLS_ISSUER=prod K8SMATIC_HELM_CLI=0
check "the error names the variables" grep -q "only one of K8SMATIC_TLS_SECRET" "$W/out"
setup K8SMATIC_ACTION=uninstall K8SMATIC_KEEP_DATA=0 K8SMATIC_REMOVE_K3S=0 || true

if [ "$failures" -gt 0 ]; then
  echo "$failures setup.sh test(s) failed; last output:"
  cat "$W/out"
  exit 1
fi
echo "setup.sh: all tests passed"
