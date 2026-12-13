package provision

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBuildBootstrapScript(t *testing.T) {
	script := BuildBootstrapScript("ronancalloway", 1000, "bsd-dev", []string{"ssh-ed25519 AAAA test@host"})
	for _, want := range []string{
		`TARGET_USER='ronancalloway'`,
		`TARGET_UID=1000`,
		`pw useradd "$TARGET_USER"`,
		`sysrc sshd_enable="YES"`,
		`doas.conf`,
		`console="comconsole,vidconsole"`,
		`ssh-ed25519 AAAA test@host`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("bootstrap script missing %q", want)
		}
	}
}

func TestGenerateCIDataISOMocked(t *testing.T) {
	outISO := filepath.Join(t.TempDir(), "cidata.iso")
	var gotBin string
	var gotArgs []string

	gotPath, err := GenerateCIDataISO(outISO, "alice", 1000, "bsd-lab", []string{"ssh-ed25519 AAAA key"}, func(name string, args ...string) ([]byte, error) {
		gotBin = name
		gotArgs = args
		return nil, nil
	})
	if err != nil {
		t.Fatalf("GenerateCIDataISO failed: %v", err)
	}
	if gotPath != outISO {
		t.Fatalf("returned %q, want %q", gotPath, outISO)
	}
	if gotBin != "xorriso" || !slices.Contains(gotArgs, "cidata") || !slices.Contains(gotArgs, outISO) {
		t.Fatalf("unexpected xorriso call: %s %v", gotBin, gotArgs)
	}
}
