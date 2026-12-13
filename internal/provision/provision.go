// Package provision handles FreeBSD guest auto-bootstrap, cidata ISO generation, and agent deployment.
package provision

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ronancalloway/bsdctl/assets"
	"github.com/ronancalloway/bsdctl/internal/instance"
	"github.com/ronancalloway/bsdctl/internal/sshutil"
)

// CmdRunner allows tests to mock xorriso invocations.
type CmdRunner func(name string, args ...string) ([]byte, error)

func defaultRunner(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

// DiscoverHostSSHPubKeys reads standard public keys from ~/.ssh.
func DiscoverHostSSHPubKeys() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	candidates := []string{
		filepath.Join(home, ".ssh", "id_ed25519.pub"),
		filepath.Join(home, ".ssh", "id_rsa.pub"),
		filepath.Join(home, ".ssh", "id_ecdsa.pub"),
	}
	var keys []string
	for _, p := range candidates {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") {
				keys = append(keys, line)
			}
		}
	}
	return keys, nil
}

// GenerateCIDataISO generates a FreeBSD nuageinit-compatible cidata.iso using xorriso.
func GenerateCIDataISO(outputISO, user string, uid int, hostname string, pubKeys []string, runner CmdRunner) (string, error) {
	if user == "" {
		return "", errors.New("user cannot be empty")
	}
	if hostname == "" {
		hostname = "freebsd"
	}
	if runner == nil {
		runner = defaultRunner
	}

	stageDir := filepath.Join(filepath.Dir(outputISO), "cidata_stage")
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return "", err
	}
	defer os.RemoveAll(stageDir)

	metaData := fmt.Sprintf("instance-id: %s\nlocal-hostname: %s\n", hostname, hostname)
	if err := os.WriteFile(filepath.Join(stageDir, "meta-data"), []byte(metaData), 0o644); err != nil {
		return "", err
	}

	userData := buildNuageinitUserData(user, uid, hostname, pubKeys)
	if err := os.WriteFile(filepath.Join(stageDir, "user-data"), []byte(userData), 0o644); err != nil {
		return "", err
	}

	_ = os.Remove(outputISO)
	out, err := runner("xorriso", "-as", "mkisofs", "-V", "cidata", "-J", "-R", "-o", outputISO, stageDir)
	if err != nil {
		return "", fmt.Errorf("xorriso failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return outputISO, nil
}

func buildNuageinitUserData(user string, uid int, hostname string, pubKeys []string) string {
	var b strings.Builder
	b.WriteString("#cloud-config\n")
	fmt.Fprintf(&b, "hostname: %s\n", hostname)
	b.WriteString("users:\n")
	fmt.Fprintf(&b, "  - name: %s\n", user)
	fmt.Fprintf(&b, "    uid: %d\n", uid)
	b.WriteString("    groups: wheel\n")
	b.WriteString("    shell: /bin/sh\n")
	if len(pubKeys) > 0 {
		b.WriteString("    ssh_authorized_keys:\n")
		for _, k := range pubKeys {
			fmt.Fprintf(&b, "      - %s\n", k)
		}
	}
	b.WriteString("runcmd:\n")
	b.WriteString("  - sysrc sshd_enable=YES\n")
	b.WriteString("  - service sshd start || true\n")
	b.WriteString("  - pkg install -y doas || true\n")
	fmt.Fprintf(&b, "  - printf 'permit nopass %s\\npermit nopass :wheel\\n' > /usr/local/etc/doas.conf\n", user)
	b.WriteString("  - sysrc -f /boot/loader.conf boot_multicons=YES boot_serial=YES console=comconsole,vidconsole\n")
	return b.String()
}

// BuildBootstrapScript creates an idempotent FreeBSD /bin/sh bootstrap script.
func BuildBootstrapScript(user string, uid int, hostname string, pubKeys []string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\nset -eu\n\n")
	fmt.Fprintf(&b, "TARGET_USER=%s\n", sshutil.ShellQuote(user))
	fmt.Fprintf(&b, "TARGET_UID=%s\n", strconv.Itoa(uid))
	fmt.Fprintf(&b, "TARGET_HOST=%s\n\n", sshutil.ShellQuote(hostname))

	b.WriteString(`if [ -n "$TARGET_HOST" ]; then
  sysrc hostname="$TARGET_HOST" >/dev/null
  hostname "$TARGET_HOST" >/dev/null 2>&1 || true
fi

# Enable serial + VGA console for seamless headless and GUI boots
if ! grep -q '^console=' /boot/loader.conf 2>/dev/null; then
  cat >> /boot/loader.conf <<'EOF'
boot_multicons="YES"
boot_serial="YES"
console="comconsole,vidconsole"
EOF
fi

# Skip full-RAM boot memtest and load virtio_balloon for dynamic host memory reporting
grep -q '^hw.memtest.tests=' /boot/loader.conf 2>/dev/null || echo 'hw.memtest.tests="0"' >> /boot/loader.conf
grep -q '^virtio_balloon_load=' /boot/loader.conf 2>/dev/null || echo 'virtio_balloon_load="YES"' >> /boot/loader.conf

# Create or adjust user with matching host UID
if ! pw usershow "$TARGET_USER" >/dev/null 2>&1; then
  pw useradd "$TARGET_USER" -u "$TARGET_UID" -m -G wheel -s /bin/sh
else
  cur_uid="$(id -u "$TARGET_USER")"
  if [ "$cur_uid" != "$TARGET_UID" ]; then
    pw usermod -n "$TARGET_USER" -u "$TARGET_UID"
  fi
  pw groupmod wheel -m "$TARGET_USER" >/dev/null 2>&1 || true
fi

HOME_DIR="$(pw usershow "$TARGET_USER" | cut -d: -f6)"
mkdir -p "$HOME_DIR/.ssh"
chmod 700 "$HOME_DIR/.ssh"
touch "$HOME_DIR/.ssh/authorized_keys"
chmod 600 "$HOME_DIR/.ssh/authorized_keys"
`)

	for _, key := range pubKeys {
		qKey := sshutil.ShellQuote(key)
		fmt.Fprintf(&b, "grep -qxF %s \"$HOME_DIR/.ssh/authorized_keys\" || printf '%%s\\n' %s >> \"$HOME_DIR/.ssh/authorized_keys\"\n", qKey, qKey)
	}

	b.WriteString(`chown -R "${TARGET_USER}" "$HOME_DIR/.ssh"

# Enable SSH daemon and disable PerSourcePenalties for QEMU user-net NAT (10.0.2.2)
grep -q "^PerSourcePenalties" /etc/ssh/sshd_config 2>/dev/null || echo "PerSourcePenalties no" >> /etc/ssh/sshd_config
grep -q "^MaxStartups" /etc/ssh/sshd_config 2>/dev/null || echo "MaxStartups 30:30:100" >> /etc/ssh/sshd_config
sysrc sshd_enable="YES" >/dev/null
service sshd start >/dev/null 2>&1 || service sshd onerestart >/dev/null 2>&1 || true

# Install & configure doas (best effort if network/pkg available)
if ! command -v doas >/dev/null 2>&1; then
  ASSUME_ALWAYS_YES=yes pkg install -y doas >/dev/null 2>&1 || true
fi
mkdir -p /usr/local/etc
printf 'permit nopass %s\npermit nopass :wheel\n' "$TARGET_USER" > /usr/local/etc/doas.conf
chmod 0440 /usr/local/etc/doas.conf
`)
	return b.String()
}

// ProvisionOverSSH applies BuildBootstrapScript over an existing SSH session.
func ProvisionOverSSH(ctx context.Context, inst *instance.InstanceConfig, paths instance.Paths, pubKeys []string) error {
	script := BuildBootstrapScript(inst.User, inst.UID, inst.Name, pubKeys)
	encoded := base64.StdEncoding.EncodeToString([]byte(script))
	remoteCmd := fmt.Sprintf("echo %s | b64decode -r | doas /bin/sh -s", sshutil.ShellQuote(encoded))
	if inst.User == "root" {
		remoteCmd = fmt.Sprintf("echo %s | b64decode -r | /bin/sh -s", sshutil.ShellQuote(encoded))
	}
	out, err := sshutil.Output(ctx, inst, paths, remoteCmd)
	if err != nil {
		return fmt.Errorf("ssh bootstrap failed: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}

// DeployGuestAgent uploads bsd-guest-agent and installs its rc.d service inside FreeBSD.
func DeployGuestAgent(ctx context.Context, inst *instance.InstanceConfig, paths instance.Paths, agentBinaryPath string) error {
	if agentBinaryPath == "" {
		return errors.New("bsd-guest-agent binary not found; run 'make build-guest' first")
	}
	if _, err := os.Stat(agentBinaryPath); err != nil {
		return fmt.Errorf("guest agent binary unavailable at %s: %w", agentBinaryPath, err)
	}

	const tmpBin = "/tmp/bsd-guest-agent.new"
	const tmpRC = "/tmp/bsd_guest_agent.rc"

	if err := sshutil.CopyFile(inst, paths, agentBinaryPath, tmpBin); err != nil {
		return err
	}

	rcEncoded := base64.StdEncoding.EncodeToString([]byte(assets.GuestAgentRCD))
	privPrefix := "doas "
	if inst.User == "root" {
		privPrefix = ""
	}

	installCmd := strings.Join([]string{
		fmt.Sprintf("printf '%%s' %s | b64decode -r > %s", sshutil.ShellQuote(rcEncoded), tmpRC),
		fmt.Sprintf("%sinstall -d /usr/local/bin /usr/local/etc/rc.d", privPrefix),
		fmt.Sprintf("%sinstall -m 0755 %s /usr/local/bin/bsd-guest-agent", privPrefix, tmpBin),
		fmt.Sprintf("%sinstall -m 0555 %s /usr/local/etc/rc.d/bsd_guest_agent", privPrefix, tmpRC),
		fmt.Sprintf("rm -f %s %s", tmpBin, tmpRC),
		fmt.Sprintf("%ssysrc bsd_guest_agent_enable=\"YES\" >/dev/null", privPrefix),
		fmt.Sprintf("%sservice bsd_guest_agent restart", privPrefix),
	}, " && ")

	out, err := sshutil.Output(ctx, inst, paths, installCmd)
	if err != nil {
		return fmt.Errorf("deploy bsd-guest-agent failed: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}
