package sshutil

import (
	"slices"
	"testing"

	"github.com/ronancalloway/bsdctl/internal/instance"
)

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"":            "''",
		"simple":      "'simple'",
		"a b":         "'a b'",
		"it's fine":   `'it'\''s fine'`,
		"$(rm -rf /)": `'$(rm -rf /)'`,
	}
	for in, want := range cases {
		if got := ShellQuote(in); got != want {
			t.Errorf("ShellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildRemoteCommand(t *testing.T) {
	got := BuildRemoteCommand("/mnt/host/my dir", []string{"sh", "-c", "echo hi"})
	want := "cd '/mnt/host/my dir' 2>/dev/null || true; 'sh' '-c' 'echo hi'"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	noCWD := BuildRemoteCommand("", []string{"uname", "-a"})
	if noCWD != "'uname' '-a'" {
		t.Fatalf("got %q", noCWD)
	}
}

func TestForwardArgs(t *testing.T) {
	inst := &instance.InstanceConfig{Name: "default", User: "ronan", SSHPort: 2222}
	paths := instance.Paths{SSHControlSock: "/tmp/ctrl.sock"}

	fwd := BuildControlForwardArgs(inst, paths, "forward", 3000, "127.0.0.1", 3000)
	if !slices.Contains(fwd, "127.0.0.1:3000:127.0.0.1:3000") || !slices.Contains(fwd, "ronan@127.0.0.1") {
		t.Fatalf("unexpected forward args: %v", fwd)
	}
}

func TestShellArgsPasswordPrompt(t *testing.T) {
	inst := &instance.InstanceConfig{Name: "default", User: "ronan", SSHPort: 2222}
	paths := instance.Paths{SSHControlSock: "/tmp/ctrl.sock"}

	keyArgs := ShellArgs(inst, paths, "", false)
	if slices.Contains(keyArgs, "PubkeyAuthentication=no") {
		t.Fatalf("did not expect PubkeyAuthentication=no when requirePassword=false: %v", keyArgs)
	}
	if !slices.Contains(keyArgs, "ControlMaster=auto") {
		t.Fatalf("expected ControlMaster=auto when requirePassword=false: %v", keyArgs)
	}

	pwArgs := ShellArgs(inst, paths, "/home/ronan", true)
	if !slices.Contains(pwArgs, "PubkeyAuthentication=no") {
		t.Fatalf("expected PubkeyAuthentication=no when requirePassword=true: %v", pwArgs)
	}
	if slices.Contains(pwArgs, "ControlMaster=auto") {
		t.Fatalf("did not expect ControlMaster=auto when requirePassword=true: %v", pwArgs)
	}
}
