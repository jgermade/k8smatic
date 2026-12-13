#!/bin/sh
# Checks the development tools before make runs anything. Go and Node.js can be
# installed by `make install` (scripts/tools.sh, into .tmp/tools/); curl and tar
# must be on the system.
set -u

. "$(dirname "$0")/versions.sh"
missing=0
fix="run make install: it gets Go and Node.js for this project (Node with nvm if you have it; no sudo)"

v=$(go_version || true)
if [ -z "$v" ]; then
	echo "go is not installed: $fix"
	missing=1
elif ! go_ok "$v"; then
	echo "go $v is too old (1.21+ needed): $fix"
	missing=1
fi

v=$(node_version || true)
if [ -z "$v" ]; then
	echo "node is not installed: $fix"
	missing=1
elif ! node_ok "$v"; then
	echo "node $v is not supported (24.11+, 22.18+ or 26+): $fix"
	missing=1
fi

for tool in curl tar; do
	if ! command -v "$tool" >/dev/null 2>&1; then
		echo "$tool is not installed: install it with your system's package manager"
		missing=1
	fi
done

[ "$missing" -eq 0 ] || exit 1
