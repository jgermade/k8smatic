package bootstrap

import (
	"context"
	"strings"
	"testing"

	"github.com/jgermade/k8smatic/internal/k3s"
)

func TestUninstall(t *testing.T) {
	// Nothing k8smatic owns: nothing happens, even with RemoveK3s.
	for name, st := range map[string]state{"none": {}, "foreign": foreignK3s()} {
		h := newFakeHost()
		h.state = st
		done, err := Uninstall(context.Background(), h, UninstallOptions{RemoveK3s: true})
		if err != nil || len(done) != 0 || h.ran("rm -rf") {
			t.Errorf("%s: %q %v", name, done, err)
		}
	}

	// Installed by k8smatic: kept unless asked to remove it.
	h := newFakeHost()
	h.state = upToDate()
	if own, _ := Ownership(context.Background(), h); own != K3sInstalled {
		t.Errorf("ownership = %s", own)
	}
	if done, err := Uninstall(context.Background(), h, UninstallOptions{}); err != nil || len(done) != 0 {
		t.Errorf("kept: %q %v", done, err)
	}
	done, err := Uninstall(context.Background(), h, UninstallOptions{RemoveK3s: true})
	if err != nil || len(done) != 1 || !h.ran("systemctl disable --now k3s", "rm -rf /etc/rancher/k3s /var/lib/rancher/k3s") {
		t.Errorf("removed: %q %v", done, err)
	}

	// Adopted: restored from the backup, never removed.
	h = newFakeHost()
	h.state = upToDate()
	h.state.config = k3s.Config{Adopted: &k3s.Adopted{}}.ConfigYAML()
	if own, _ := Ownership(context.Background(), h); own != K3sAdopted {
		t.Errorf("ownership = %s", own)
	}
	done, err = Uninstall(context.Background(), h, UninstallOptions{RemoveK3s: true})
	if err != nil || len(done) != 1 || !strings.Contains(done[0], "restore") ||
		!h.ran(k3s.BackupDir, `cp -p "$d/config.yaml"`, "systemctl restart k3s") || h.ran("systemctl disable --now k3s") {
		t.Errorf("adopted: %q %v", done, err)
	}

	// Without privileges nothing runs.
	h = newFakeHost()
	h.facts = strings.Replace(readyFacts, "sudo=root", "sudo=no", 1)
	if _, err := Uninstall(context.Background(), h, UninstallOptions{RemoveK3s: true}); err == nil {
		t.Error("no privileges accepted")
	}
}
