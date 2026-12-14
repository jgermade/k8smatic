#!/bin/sh
# Downloads the pinned k3d binary into .tmp/bin/k3d (local development only:
# `make up` runs its throwaway cluster with it; never shipped). The checksums
# were taken from the release's checksums.txt when the version was pinned; bump
# K3D_VERSION and the four sums together.
set -eu

K3D_VERSION=v5.9.0
dest=${1:-.tmp/bin}

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) echo "k3d.sh: unsupported architecture $(uname -m)" >&2; exit 1 ;;
esac
case "$os-$arch" in
linux-amd64) sum=06d8f25bc3a971c4eb29e0ff08429b180402db0f4dec838c9eac427e296800a0 ;;
linux-arm64) sum=03cde5cf23e6e8e67de5a039ecf26e5b85aca82fba3e5d13dadf904cd218a250 ;;
darwin-amd64) sum=b4aabc37534f95b9c764e7823f2df923f50d57600837aa60a06266cce47db732 ;;
darwin-arm64) sum=fe106541d5d0a3f18debcd4d432a16f8c0ce3e6ddc06f8fbb6f696a122313e00 ;;
*) echo "k3d.sh: no pinned build for $os-$arch" >&2; exit 1 ;;
esac

if [ -x "$dest/k3d" ] && "$dest/k3d" version 2>/dev/null | grep -q "k3d version $K3D_VERSION\$"; then
	exit 0
fi

mkdir -p "$dest"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
url="https://github.com/k3d-io/k3d/releases/download/$K3D_VERSION/k3d-$os-$arch"
echo "downloading $url" >&2
curl -fsSL -o "$tmp/k3d" "$url"
if command -v sha256sum >/dev/null; then
	got=$(sha256sum "$tmp/k3d" | cut -d' ' -f1)
else
	got=$(shasum -a 256 "$tmp/k3d" | cut -d' ' -f1)
fi
if [ "$got" != "$sum" ]; then
	echo "k3d.sh: checksum mismatch for $url: got $got, want $sum" >&2
	exit 1
fi
chmod 0755 "$tmp/k3d"
mv "$tmp/k3d" "$dest/k3d"
