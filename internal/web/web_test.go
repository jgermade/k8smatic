package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestHandlerServesBuiltUI(t *testing.T) {
	h := handler(fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html><title>k8smatic</title>")},
		"assets/app.js": {Data: []byte("console.log(1)")},
	})

	rec := get(t, h, "/")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "k8smatic") {
		t.Fatalf("GET / = %d %q", rec.Code, rec.Body.String())
	}
	if rec := get(t, h, "/assets/app.js"); rec.Code != http.StatusOK {
		t.Fatalf("GET /assets/app.js = %d", rec.Code)
	}
}

func TestHandlerWithoutBuild(t *testing.T) {
	rec := get(t, handler(fstest.MapFS{".gitkeep": {}}), "/")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET / = %d, want 503", rec.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	for _, fsys := range []fstest.MapFS{{"index.html": {}}, {}} {
		rec := get(t, handler(fsys), "/")
		csp := rec.Header().Get("Content-Security-Policy")
		if csp != ContentSecurityPolicy {
			t.Errorf("CSP = %q", csp)
		}
		for _, unsafe := range []string{"unsafe-eval", "unsafe-inline"} {
			if strings.Contains(csp, unsafe) {
				t.Errorf("CSP must not allow %s: %q", unsafe, csp)
			}
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("missing nosniff")
		}
	}
}

func TestEmbeddedHandlerBuilds(t *testing.T) {
	// Works with or without a web build; it must never panic.
	_ = get(t, Handler(), "/")
}

func TestDirHandlerReadsChangesFromDisk(t *testing.T) {
	dir := t.TempDir()
	h := DirHandler(dir)
	if rec := get(t, h, "/"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("before a build: %d", rec.Code)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := get(t, h, "/")
	if rec.Code != http.StatusOK || rec.Body.String() != "v2" || rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("after a build: %d %q", rec.Code, rec.Body.String())
	}
}
