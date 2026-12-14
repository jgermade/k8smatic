package helmcli

import (
	"os"
	"regexp"
	"testing"
)

// The CLI must match the embedded SDK: bump both together.
func TestVersionMatchesTheSDK(t *testing.T) {
	data, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`helm\.sh/helm/v4 (v\S+)`).FindSubmatch(data)
	if m == nil || string(m[1]) != Version {
		t.Fatalf("go.mod has helm %s, helmcli.Version is %s: re-pin the CLI and its checksums", m[1], Version)
	}
}
