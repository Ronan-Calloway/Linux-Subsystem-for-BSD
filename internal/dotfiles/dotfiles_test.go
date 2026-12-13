package dotfiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScaffoldFreeBSDI3(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dotfiles-bsd")
	if err := ScaffoldFreeBSDI3(dir); err != nil {
		t.Fatalf("ScaffoldFreeBSDI3 failed: %v", err)
	}

	expected := []string{
		"i3/config",
		"polybar/config.ini",
		"polybar/launch.sh",
		"polybar/bsd-sysinfo.sh",
		"picom/picom.conf",
		"rofi/config.rasi",
		"xinitrc",
		"install-freebsd-i3.sh",
	}
	for _, rel := range expected {
		if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
			t.Errorf("missing scaffolded file %s: %v", rel, err)
		}
	}

	picomBytes, _ := os.ReadFile(filepath.Join(dir, "picom/picom.conf"))
	if !strings.Contains(string(picomBytes), `backend = "xrender"`) {
		t.Errorf("picom.conf should use VM-friendly xrender backend")
	}

	instBytes, _ := os.ReadFile(filepath.Join(dir, "install-freebsd-i3.sh"))
	if !strings.Contains(string(instBytes), "pkg install -y") {
		t.Errorf("install script should use FreeBSD pkg install")
	}

	sysinfoBytes, _ := os.ReadFile(filepath.Join(dir, "polybar/bsd-sysinfo.sh"))
	if !strings.Contains(string(sysinfoBytes), "sysctl") {
		t.Errorf("polybar sysinfo script should use FreeBSD sysctl")
	}
}
