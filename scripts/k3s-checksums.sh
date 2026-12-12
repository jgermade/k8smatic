#!/bin/sh
# Prints the Go map entry that pins a k3s release in internal/k3s/k3s.go.
# Usage: scripts/k3s-checksums.sh v1.37.3+k3s1
# Review the output, paste it into `releases`, and update DefaultVersion if needed.
set -eu
version=${1:?usage: $0 <k3s version, e.g. v1.37.3+k3s1>}
base="https://github.com/k3s-io/k3s/releases/download/$(printf %s "$version" | sed 's/+/%2B/g')"

sum() { # <checksum file arch> <asset name>
  curl -fsSL "$base/sha256sum-$1.txt" | awk -v n="$2" '$2 == n { print $1 }'
}

amd64=$(sum amd64 k3s)
arm64=$(sum arm64 k3s-arm64)
armhf=$(sum arm k3s-armhf)
for s in "$amd64" "$arm64" "$armhf"; do
  [ ${#s} -eq 64 ] || { echo "missing checksum for $version" >&2; exit 1; }
done

cat <<GO
	"$version": {
		Version: "$version",
		SHA256: map[string]string{
			"x86_64":  "$amd64",
			"aarch64": "$arm64",
			"armv7l":  "$armhf",
		},
	},
GO
