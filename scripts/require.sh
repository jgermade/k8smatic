#!/bin/sh
# Checks the development tools before make runs anything, and says how to
# install what is missing. Go 1.21 or newer is enough: it downloads the exact
# toolchain go.mod asks for by itself (GOTOOLCHAIN=auto). Node: the versions
# vite-plus supports (see node_ok).
set -u

os=$(uname -s)
missing=0

# hint MAC LINUX: how to install, for this system.
hint() {
	case "$os" in
	Darwin) echo "    install: $1" ;;
	*) echo "    install: $2" ;;
	esac
}

# version_ge A B: true when version A >= B (major.minor, numeric).
version_ge() {
	a_major=${1%%.*}; a_rest=${1#*.}; a_minor=${a_rest%%.*}
	b_major=${2%%.*}; b_rest=${2#*.}; b_minor=${b_rest%%.*}
	[ "$a_major" -gt "$b_major" ] || { [ "$a_major" -eq "$b_major" ] && [ "$a_minor" -ge "$b_minor" ]; }
}

if command -v go >/dev/null 2>&1; then
	v=$(go env GOVERSION 2>/dev/null | sed 's/^go//')
	if ! version_ge "${v:-0.0}" 1.21; then
		echo "go $v is too old: 1.21 or newer is needed (it then fetches the version in go.mod)"
		hint "brew install go" "https://go.dev/dl/"
		missing=1
	fi
else
	echo "go is not installed (or not in PATH)"
	hint "brew install go" "https://go.dev/dl/ (or your package manager's golang package, 1.21+)"
	missing=1
fi

# vite-plus supports Node ^22.18, ^24.11 or >=26 (25 is not supported).
node_ok() {
	major=${1%%.*}; rest=${1#*.}; minor=${rest%%.*}
	case "$major" in
	22) [ "$minor" -ge 18 ] ;;
	24) [ "$minor" -ge 11 ] ;;
	*) [ "$major" -ge 26 ] ;;
	esac
}
if command -v node >/dev/null 2>&1; then
	v=$(node --version | sed 's/^v//')
	if ! node_ok "$v"; then
		echo "node $v is not supported: use 24.11+ (recommended), 22.18+ or 26+"
		hint "brew install node@24 && brew link --overwrite --force node@24 (or nvm install 24)" "https://nodejs.org/ (or nvm install 24)"
		missing=1
	fi
else
	echo "node is not installed (or not in PATH): 24 is recommended"
	hint "brew install node@24 && brew link --overwrite --force node@24 (or nvm install 24)" "https://nodejs.org/ (or nvm install 24)"
	missing=1
fi

for tool in npm curl; do
	if ! command -v "$tool" >/dev/null 2>&1; then
		echo "$tool is not installed (or not in PATH)"
		missing=1
	fi
done

if [ "$missing" -ne 0 ]; then
	echo "Install the tools above, open a new terminal, then run make again." >&2
	exit 1
fi
