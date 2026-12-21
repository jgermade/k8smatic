#!/bin/sh
# k8smatic setup: install, reinstall, update or uninstall k8smatic on this
# server.
#
#   curl -fsSL https://jgermade.github.io/k8smatic/setup.sh | sudo sh
#
# It asks its questions on the terminal. Unattended use sets them instead:
#   K8SMATIC_ACTION      install | reinstall | update | uninstall
#   K8SMATIC_VERSION     a release tag such as v0.1.0 (default: the newest)
#   K8SMATIC_DOMAIN      serve the UI at https://<domain>; "none" for an SSH tunnel
#   K8SMATIC_ACME_EMAIL  Let's Encrypt account email (with a domain)
#   K8SMATIC_TLS_SECRET, K8SMATIC_TLS_ISSUER, K8SMATIC_TLS_CERTRESOLVER
#                        (at most one) use a certificate source the cluster
#                        already has instead of Let's Encrypt: a TLS Secret of
#                        the k8smatic namespace, a cert-manager ClusterIssuer
#                        or a Traefik ACME resolver (no email is then asked)
#   K8SMATIC_KEEP_DATA   uninstall: 1 keeps the users and settings
#   K8SMATIC_REMOVE_K3S  uninstall: 1 removes a k3s that k8smatic installed
#   K8SMATIC_HELM_CLI    install/reinstall: 1 also installs the helm CLI for
#                        manual use (k8smatic itself embeds Helm)
#   K8SMATIC_YES         1 accepts k8smatic init's questions (adopting a k3s,
#                        firewall changes)
#
# The binary is downloaded from the GitHub release and checked against the
# release's checksums.txt before it runs. Everything else is done by the
# k8smatic binary itself (init --local, install, uninstall).

set -eu

REPO="jgermade/k8smatic"
DOWNLOAD_BASE="${K8SMATIC_DOWNLOAD_BASE:-https://github.com/$REPO/releases/download}"
RELEASES_API="${K8SMATIC_RELEASES_API:-https://api.github.com/repos/$REPO/releases?per_page=1}"
PREFIX="${K8SMATIC_PREFIX:-/usr/local}"
BIN="$PREFIX/bin/k8smatic"
TTY="${K8SMATIC_TTY:-/dev/tty}"

bold() { printf '\033[1m%s\033[0m\n' "$*"; }
info() { printf '%s\n' "$*"; }
fail() { printf 'error: %s\n' "$*" >&2; exit 1; }

# ask PROMPT DEFAULT: reads an answer from the terminal (stdin is the script
# when piped from curl).
ask() {
  if [ ! -r "$TTY" ]; then
    fail "no terminal to ask \"$1\": set the K8SMATIC_* variables (see the top of this script)"
  fi
  printf '%s ' "$1" >"$TTY"
  read -r answer <"$TTY" || answer=""
  [ -n "$answer" ] || answer="$2"
  printf '%s' "$answer"
}

yes_no() { # PROMPT DEFAULT(y|n)
  case "$(ask "$1" "$2")" in
    y | Y | yes | YES | s | S | si | SI) return 0 ;;
    *) return 1 ;;
  esac
}

fetch() { # URL OUTPUT
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --retry 3 -o "$2" "$1"
  elif command -v wget >/dev/null 2>&1; then
    wget -q -O "$2" "$1"
  else
    fail "curl or wget is required"
  fi
}

# ---- checks

[ "$(uname -s)" = "Linux" ] || fail "k8smatic setup runs on the Linux server itself"
if [ "$(id -u)" != 0 ] && [ -z "${K8SMATIC_PREFIX:-}" ]; then
  fail "run it as root: curl -fsSL https://jgermade.github.io/k8smatic/setup.sh | sudo sh"
fi
case "$(uname -m)" in
  x86_64 | amd64) ARCH=amd64 ;;
  aarch64 | arm64) ARCH=arm64 ;;
  armv7l) ARCH=armv7 ;;
  *) fail "unsupported architecture $(uname -m)" ;;
esac
command -v sha256sum >/dev/null 2>&1 || fail "sha256sum is required"
# k8smatic keeps the cluster's kubeconfig under root's config directory;
# sudo may keep the caller's HOME, so pin it.
if [ "$(id -u)" = 0 ] && [ -z "${K8SMATIC_PREFIX:-}" ]; then
  HOME="$(getent passwd root | cut -d: -f6)"
  export HOME
fi

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# ---- releases

latest_version() {
  fetch "$RELEASES_API" "$TMP/releases.json" || fail "cannot list the k8smatic releases"
  tag="$(sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' "$TMP/releases.json" | head -n 1)"
  [ -n "$tag" ] || fail "no k8smatic release found"
  printf '%s' "$tag"
}

# install_binary VERSION: downloads, verifies and installs the binary.
install_binary() {
  asset="k8smatic-linux-$ARCH"
  info "Downloading k8smatic $1 ($asset)..."
  fetch "$DOWNLOAD_BASE/$1/$asset" "$TMP/$asset" || fail "cannot download $asset of $1"
  fetch "$DOWNLOAD_BASE/$1/checksums.txt" "$TMP/checksums.txt" || fail "cannot download the checksums of $1"
  grep " $asset\$" "$TMP/checksums.txt" >"$TMP/sum" || fail "$asset is not in the checksums of $1"
  (cd "$TMP" && sha256sum -c sum >/dev/null 2>&1) || fail "checksum mismatch for $asset: not installing it"
  mkdir -p "$(dirname "$BIN")"
  install -m 0755 "$TMP/$asset" "$BIN.new"
  mv "$BIN.new" "$BIN"
  info "Installed $BIN ($("$BIN" version))."
}

# ---- questions

# ask_domain DEFAULT: sets domain and email. DEFAULT is "none" for a new
# install and "keep" for a reinstall (keep the current domain).
ask_domain() {
  domain="${K8SMATIC_DOMAIN:-}"
  if [ -z "$domain" ]; then
    info ""
    info "With a domain that points to this server, the UI is served over HTTPS with a"
    info "Let's Encrypt certificate, and passkeys work. Without one, you reach it through"
    info "an SSH tunnel. Passkeys are tied to the domain: changing it later means"
    info "registering them again (sign-in by email keeps working)."
    [ -r "$TTY" ] || fail "no terminal to ask for the domain: set K8SMATIC_DOMAIN"
    domain="$(ask "Domain for the UI (blank: $1, \"none\" for an SSH tunnel):" "$1")"
  fi
  email="${K8SMATIC_ACME_EMAIL:-}"
  tls_flags
  if [ "$domain" != none ] && [ "$domain" != keep ] && [ -z "$email" ] && [ -z "$tls" ]; then
    [ -r "$TTY" ] || fail "no terminal to ask for the Let's Encrypt email: set K8SMATIC_ACME_EMAIL"
    email="$(ask "Email for Let's Encrypt (expiry notices):" "")"
    [ -n "$email" ] || fail "a domain needs an email for Let's Encrypt"
  fi
}

# tls_flags: sets tls to the install flag for the K8SMATIC_TLS_* variable
# that is set ("" for Let's Encrypt), failing when more than one is.
tls_flags() {
  tls=""
  n=0
  if [ -n "${K8SMATIC_TLS_SECRET:-}" ]; then tls="--tls-secret=$K8SMATIC_TLS_SECRET"; n=$((n + 1)); fi
  if [ -n "${K8SMATIC_TLS_ISSUER:-}" ]; then tls="--tls-issuer=$K8SMATIC_TLS_ISSUER"; n=$((n + 1)); fi
  if [ -n "${K8SMATIC_TLS_CERTRESOLVER:-}" ]; then tls="--tls-certresolver=$K8SMATIC_TLS_CERTRESOLVER"; n=$((n + 1)); fi
  [ "$n" -le 1 ] || fail "set only one of K8SMATIC_TLS_SECRET, K8SMATIC_TLS_ISSUER and K8SMATIC_TLS_CERTRESOLVER"
}

# ---- actions

# run_k8smatic ARGS: runs the binary with the terminal as stdin, so init can
# ask before adopting a k3s or changing the firewall.
run_k8smatic() {
  if [ "${K8SMATIC_YES:-}" = 1 ]; then
    "$BIN" "$@" </dev/null
  elif [ -r "$TTY" ]; then
    "$BIN" "$@" <"$TTY"
  else
    "$BIN" "$@" </dev/null
  fi
}

# ask_helm_cli: sets helm_cli to 1 when the helm CLI should be installed.
ask_helm_cli() {
  helm_cli="${K8SMATIC_HELM_CLI:-}"
  if [ -e /var/lib/k8smatic/helm-cli ]; then
    helm_cli=1 # installed by k8smatic before: init keeps it updated
    return
  fi
  if existing="$(command -v helm 2>/dev/null)"; then
    info ""
    info "helm $(helm version --short 2>/dev/null || true) is already installed at $existing."
    info "k8smatic leaves it as is; it works with the releases k8smatic manages."
    helm_cli=0
    return
  fi
  if [ -z "$helm_cli" ]; then
    [ -r "$TTY" ] || fail "no terminal to ask about the helm CLI: set K8SMATIC_HELM_CLI"
    info ""
    info "k8smatic embeds Helm and does not need the helm command. It can also install"
    info "the helm CLI (same version, checksum verified) if you want to use it by hand."
    helm_cli=0
    yes_no "Install the helm CLI too? [y/N]" n && helm_cli=1
  fi
}

deploy() { # DOMAIN EMAIL
  init_flags=""
  [ "${K8SMATIC_YES:-}" = 1 ] && init_flags="--take-over-k3s --yes"
  [ "${helm_cli:-0}" = 1 ] && init_flags="$init_flags --helm-cli"
  bold "Preparing k3s on this server..."
  # shellcheck disable=SC2086 # init_flags is a list of flags
  run_k8smatic init --local $init_flags
  bold "Deploying the k8smatic UI..."
  # $tls is one flag or empty: unquoted so that empty adds no argument.
  # shellcheck disable=SC2086
  case "$1" in
    keep) run_k8smatic install $tls ;;
    none) run_k8smatic install --no-domain ;;
    *)
      if [ -n "$2" ]; then
        run_k8smatic install --domain "$1" --acme-email "$2" $tls
      else
        run_k8smatic install --domain "$1" $tls
      fi
      ;;
  esac
}

do_install() {
  version="${K8SMATIC_VERSION:-$(latest_version)}"
  ask_domain none
  ask_helm_cli
  install_binary "$version"
  deploy "$domain" "$email"
}

do_update() {
  current="$("$BIN" version)"
  version="${K8SMATIC_VERSION:-$(latest_version)}"
  if [ "$current" = "$version" ]; then
    info "k8smatic $current is already the newest release; redeploying it."
  else
    info "Updating k8smatic $current to $version."
  fi
  install_binary "$version"
  bold "Updating k3s on this server..."
  run_k8smatic init --local
  bold "Updating the k8smatic UI..."
  run_k8smatic install
}

do_reinstall() {
  current="$("$BIN" version)"
  version="${K8SMATIC_VERSION:-$current}"
  ask_domain keep
  ask_helm_cli
  install_binary "$version"
  deploy "$domain" "$email"
}

do_uninstall() {
  flags="--local"
  keep="${K8SMATIC_KEEP_DATA:-}"
  if [ -z "$keep" ]; then
    [ -r "$TTY" ] || fail "no terminal to ask: set K8SMATIC_KEEP_DATA"
    yes_no "Keep the users and settings, for a later install? [y/N]" n && keep=1
  fi
  [ "$keep" = 1 ] && flags="$flags --keep-data"
  remove="${K8SMATIC_REMOVE_K3S:-}"
  if [ -z "$remove" ]; then
    info ""
    info "If k8smatic installed k3s here, it can remove it too, with every workload and"
    info "its data. A k3s that k8smatic adopted is never removed: it gets its original"
    info "settings back."
    [ -r "$TTY" ] || fail "no terminal to ask: set K8SMATIC_REMOVE_K3S"
    yes_no "Remove a k3s that k8smatic installed? [y/N]" n && remove=1
  fi
  [ "$remove" = 1 ] && flags="$flags --remove-k3s"
  # shellcheck disable=SC2086 # flags is a list of flags
  run_k8smatic uninstall $flags
  rm -f "$BIN"
  if [ "$keep" != 1 ] && [ "$remove" = 1 ]; then
    rm -rf "${XDG_CONFIG_HOME:-$HOME/.config}/k8smatic"
  fi
  rm -rf "${XDG_CACHE_HOME:-$HOME/.cache}/k8smatic"
  info "Removed $BIN."
}

# ---- menu

bold "k8smatic setup"
action="${K8SMATIC_ACTION:-}"
if [ -z "$action" ] && [ ! -r "$TTY" ]; then
  fail "no terminal to ask on: set K8SMATIC_ACTION and the other K8SMATIC_* variables (see the top of this script)"
fi
if [ -z "$action" ]; then
  if [ -x "$BIN" ]; then
    info "k8smatic $("$BIN" version) is installed on this server."
    info "  1) Update to the newest release"
    info "  2) Reinstall (change the domain)"
    info "  3) Uninstall"
    info "  q) Quit"
    case "$(ask "Choose [1]:" 1)" in
      1) action=update ;;
      2) action=reinstall ;;
      3) action=uninstall ;;
      *) exit 0 ;;
    esac
  else
    info "k8smatic is not installed on this server."
    info "  1) Install"
    info "  q) Quit"
    case "$(ask "Choose [1]:" 1)" in
      1) action=install ;;
      *) exit 0 ;;
    esac
  fi
fi

case "$action" in
  install)
    [ -x "$BIN" ] && fail "k8smatic is already installed: choose update or reinstall"
    do_install
    ;;
  update)
    [ -x "$BIN" ] || fail "k8smatic is not installed"
    do_update
    ;;
  reinstall)
    [ -x "$BIN" ] || fail "k8smatic is not installed"
    do_reinstall
    ;;
  uninstall)
    [ -x "$BIN" ] || fail "k8smatic is not installed"
    do_uninstall
    ;;
  *) fail "unknown action \"$action\": use install, reinstall, update or uninstall" ;;
esac
