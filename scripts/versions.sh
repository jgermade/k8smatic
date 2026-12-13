# Version rules shared by require.sh and tools.sh (sourced, not run).

# go_ok VERSION: Go 1.21+ is enough, since it downloads the go.mod version
# itself (GOTOOLCHAIN=auto).
go_ok() {
	major=${1%%.*}; rest=${1#*.}; minor=${rest%%.*}
	[ "$major" -gt 1 ] 2>/dev/null || { [ "$major" -eq 1 ] && [ "$minor" -ge 21 ]; } 2>/dev/null
}

# node_ok VERSION: what vite-plus supports, ^22.18 || ^24.11 || >=26.
node_ok() {
	major=${1%%.*}; rest=${1#*.}; minor=${rest%%.*}
	case "$major" in
	22) [ "$minor" -ge 18 ] ;;
	24) [ "$minor" -ge 11 ] ;;
	*) [ "$major" -ge 26 ] 2>/dev/null ;;
	esac
}

go_version() { command -v go >/dev/null 2>&1 && go env GOVERSION 2>/dev/null | sed 's/^go//'; }
node_version() { command -v node >/dev/null 2>&1 && node --version | sed 's/^v//'; }
