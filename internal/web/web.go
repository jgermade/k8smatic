// Package web serves the embedded web UI.
//
// The UI is built from web/ with Vite+ into internal/web/dist, which go:embed
// picks up. Without a build, dist holds only .gitkeep and the handler answers
// 503 so that `go build` and `go test` work without Node.
//
// The handler is served by `k8smatic ui` behind internal/server, which puts the
// API and its sign-in checks in front of it.
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"os"
)

//go:embed all:dist
var embedded embed.FS

// ContentSecurityPolicy is sent with every response. Neither 'unsafe-eval' nor
// 'unsafe-inline': jq79 runs with safeEval and precompiled functions, and its
// component styles apply under style-src 'self' (verified in a browser in M0).
const ContentSecurityPolicy = "default-src 'self'; script-src 'self'; " +
	"style-src 'self'; img-src 'self' data:; connect-src 'self'; " +
	"object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'"

// Handler serves the built UI from the embedded dist directory.
func Handler() http.Handler {
	dist, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic(err) // the embed pattern guarantees dist exists
	}
	return handler(dist)
}

// DevDirEnv names a directory to serve the UI from instead of the embedded
// build, for local development (`make up` rebuilds it on every change). Only
// `k8smatic ui` reads it; the in-cluster server always uses the embedded UI.
const DevDirEnv = "K8SMATIC_DEV_WEB_DIR"

// DevSMTPEnv is a mail server ("host:port", no TLS) to prefill in the setup
// form, for local development (`make up` sets it to Mailpit). Only `k8smatic
// ui` reads it.
const DevSMTPEnv = "K8SMATIC_DEV_SMTP"

// DirHandler serves a built UI from a directory on disk.
func DirHandler(dir string) http.Handler { return handler(os.DirFS(dir)) }

func handler(dist fs.FS) http.Handler {
	files := http.FileServerFS(dist)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", ContentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if _, err := fs.Stat(dist, "index.html"); err != nil {
			http.Error(w, "web UI not built: run the web build first", http.StatusServiceUnavailable)
			return
		}
		files.ServeHTTP(w, r)
	})
}
