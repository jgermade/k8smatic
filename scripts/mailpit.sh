#!/bin/sh
# Downloads the pinned Mailpit binary into .tmp/bin/mailpit (development and E2E
# only; never shipped). The checksums were taken from the release tarballs when
# the version was pinned; bump MAILPIT_VERSION and the four sums together.
set -eu

MAILPIT_VERSION=v1.35.0
dest=${1:-.tmp/bin}

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) echo "mailpit.sh: unsupported architecture $(uname -m)" >&2; exit 1 ;;
esac
case "$os-$arch" in
linux-amd64) sum=5e1aa072d22fbd7a171a1cd55ae98ae6b9f237dee90ad9c9779c48e11674f130 ;;
linux-arm64) sum=506ae5fe69ccbc01b6c55fa346b9ee5da5b2c7a88d544619907c9133dcc37f6a ;;
darwin-amd64) sum=a0d94ea13e8aefa3981dfd3a73fbdb49891d9b43e4e40b42b610b96a91ad8509 ;;
darwin-arm64) sum=fe06e41ba3d4d91687377236a05c3d11adc2736c7576d52fb0debcc9dedc1b76 ;;
*) echo "mailpit.sh: no pinned build for $os-$arch" >&2; exit 1 ;;
esac

if [ -x "$dest/mailpit" ] && "$dest/mailpit" version 2>/dev/null | grep -q "$MAILPIT_VERSION"; then
	exit 0
fi

mkdir -p "$dest"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
url="https://github.com/axllent/mailpit/releases/download/$MAILPIT_VERSION/mailpit-$os-$arch.tar.gz"
echo "downloading $url" >&2
curl -fsSL -o "$tmp/mailpit.tar.gz" "$url"
if command -v sha256sum >/dev/null; then
	got=$(sha256sum "$tmp/mailpit.tar.gz" | cut -d' ' -f1)
else
	got=$(shasum -a 256 "$tmp/mailpit.tar.gz" | cut -d' ' -f1)
fi
if [ "$got" != "$sum" ]; then
	echo "mailpit.sh: checksum mismatch for $url: got $got, want $sum" >&2
	exit 1
fi
tar -xzf "$tmp/mailpit.tar.gz" -C "$tmp" mailpit
mv "$tmp/mailpit" "$dest/mailpit"
chmod 0755 "$dest/mailpit"
