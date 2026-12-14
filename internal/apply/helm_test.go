package apply

import (
	"os"
	"path/filepath"
	"testing"

	"helm.sh/helm/v4/pkg/cli"
)

func TestInCluster(t *testing.T) {
	dir := t.TempDir()
	orig := serviceAccountDir
	serviceAccountDir = dir
	t.Cleanup(func() { serviceAccountDir = orig })
	os.WriteFile(filepath.Join(dir, "token"), []byte("tok\n"), 0o600)

	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	s := cli.New()
	inCluster(s)
	if s.KubeAPIServer != "" {
		t.Error("outside a pod nothing is set")
	}

	t.Setenv("KUBERNETES_SERVICE_HOST", "10.43.0.1")
	t.Setenv("KUBERNETES_SERVICE_PORT", "443")
	s = cli.New()
	inCluster(s)
	if s.KubeAPIServer != "https://10.43.0.1:443" || s.KubeToken != "tok" || s.KubeCaFile != filepath.Join(dir, "ca.crt") {
		t.Errorf("settings = %q %q %q", s.KubeAPIServer, s.KubeToken, s.KubeCaFile)
	}
}
