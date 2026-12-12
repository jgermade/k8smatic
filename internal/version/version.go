// Package version holds build metadata, set at link time with -ldflags.
package version

// Version is overridden at build time:
//
//	go build -ldflags "-X github.com/jgermade/k8smatic/internal/version.Version=v0.1.0"
var Version = "dev"
