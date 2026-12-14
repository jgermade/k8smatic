#!/bin/sh
# Gets Go and Node.js when the ones in PATH are missing or too old (see
# versions.sh), with no sudo and nothing installed system-wide. Node comes from
# nvm when it is installed (`nvm install`, which reads .nvmrc), otherwise both
# are downloaded into .tmp/tools/. .tmp/tools/node is then a link to the nvm
# version or the download; the Makefile puts .tmp/tools/*/bin first in PATH. Archives are checked against
# sha256 sums taken from go.dev and nodejs.org when the versions were pinned;
# bump a version and its four sums together.
set -eu

GO_VERSION=1.27.5
NODE_VERSION=24.24.0

root=$(cd "$(dirname "$0")/.." && pwd)
. "$root/scripts/versions.sh"
tools="$root/.tmp/tools"
export PATH="$tools/go/bin:$tools/node/bin:$PATH"

os=$(uname -s)
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) echo "tools.sh: no pinned Go and Node for $(uname -m): install them yourself (make require says which)" >&2; exit 1 ;;
esac

sha256() {
	if command -v sha256sum >/dev/null; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi
}

# fetch URL SUM DEST STRIP: download, verify, then unpack into DEST (replaced
# only once everything succeeded).
fetch() {
	tmp=$(mktemp -d "$root/.tmp/tools-dl.XXXXXX")
	trap 'rm -rf "$tmp"' EXIT
	echo "downloading $1" >&2
	curl -fsSL -o "$tmp/archive.tar.gz" "$1"
	got=$(sha256 "$tmp/archive.tar.gz")
	if [ "$got" != "$2" ]; then
		echo "tools.sh: checksum mismatch for $1: got $got, want $2" >&2
		exit 1
	fi
	mkdir "$tmp/out"
	tar -xzf "$tmp/archive.tar.gz" -C "$tmp/out" --strip-components "$4"
	rm -rf "$3"
	mkdir -p "$(dirname "$3")"
	mv "$tmp/out" "$3"
	rm -rf "$tmp"
	trap - EXIT
}

mkdir -p "$root/.tmp"

v=$(go_version || true)
if [ -n "$v" ] && go_ok "$v"; then
	echo "go $v: ok"
else
	case "$os-$arch" in
	Darwin-amd64) sum=830cfc7aa9cac957f03908131bee2a0e0e5d5b22f1596e2b5dcdd8740e1ee597 ;;
	Darwin-arm64) sum=fc3e42ad253316ca380b8c79650e5949a2070035240bcba14020400eef19d2b0 ;;
	Linux-amd64) sum=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91 ;;
	Linux-arm64) sum=6646f0fca41f88090aef3ebbfc2b93a80b33c329f16f8a140302809eea0ebbdb ;;
	*) echo "tools.sh: no pinned Go for $os-$arch" >&2; exit 1 ;;
	esac
	goos=$(echo "$os" | tr '[:upper:]' '[:lower:]')
	fetch "https://go.dev/dl/go$GO_VERSION.$goos-$arch.tar.gz" "$sum" "$tools/go" 1
	echo "go $GO_VERSION: installed in .tmp/tools/go"
fi

v=$(node_version || true)
nvm_sh="${NVM_DIR:-$HOME/.nvm}/nvm.sh"
if [ -n "$v" ] && node_ok "$v"; then
	echo "node $v: ok"
elif [ -s "$nvm_sh" ]; then
	# nvm is a shell function: load it here. It reads .nvmrc and verifies
	# what it downloads.
	node_bin=$(
		cd "$root"
		set +eu
		. "$nvm_sh" >/dev/null
		nvm install >&2 || exit 1
		dirname "$(nvm which "$(cat .nvmrc)")"
	)
	[ -x "$node_bin/node" ] || { echo "tools.sh: nvm install did not give a node" >&2; exit 1; }
	v=$("$node_bin/node" --version | sed 's/^v//')
	node_ok "$v" || { echo "tools.sh: nvm installed node $v, which is not supported" >&2; exit 1; }
	rm -rf "$tools/node"
	mkdir -p "$tools"
	ln -s "$(dirname "$node_bin")" "$tools/node"
	echo "node $v: from nvm (also: nvm use, in this directory)"
else
	narch=$arch
	[ "$arch" = amd64 ] && narch=x64
	case "$os-$narch" in
	Darwin-arm64) sum=a729e07b7a04780eaf657544ab0a6d6c25a64a06f835cbc4caf50d9fe4126e14 ;;
	Darwin-x64) sum=584e8ea7a28ae61bd74d550c23883026b6febf7c0def35588a0ff62128875272 ;;
	Linux-arm64) sum=b6f6681e3560e4d61ffbcd6686e25640624276f4b6b28015647bbeee0fb9a5a8 ;;
	Linux-x64) sum=dde10a3a9dc4b3a942ecd0aef322dd9ed3ad869eebe7988cfba8101efd6ea937 ;;
	*) echo "tools.sh: no pinned Node for $os-$narch" >&2; exit 1 ;;
	esac
	nos=$(echo "$os" | tr '[:upper:]' '[:lower:]')
	fetch "https://nodejs.org/dist/v$NODE_VERSION/node-v$NODE_VERSION-$nos-$narch.tar.gz" "$sum" "$tools/node" 1
	echo "node $NODE_VERSION: installed in .tmp/tools/node (no nvm found)"
fi
