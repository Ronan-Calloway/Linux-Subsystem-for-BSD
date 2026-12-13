package fileshare

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/ronancalloway/bsdctl/internal/config"
	"github.com/ronancalloway/bsdctl/internal/instance"
	"github.com/ronancalloway/bsdctl/internal/sshutil"
)

var sftpServerCandidates = []string{
	"/usr/lib/ssh/sftp-server",
	"/usr/libexec/openssh/sftp-server",
	"/usr/lib/openssh/sftp-server",
	"/usr/libexec/sftp-server",
}

// FindSFTPServer locates OpenSSH's sftp-server binary on the Linux host.
func FindSFTPServer() (string, error) {
	if env := os.Getenv("BSDCTL_SFTP_SERVER"); env != "" {
		if _, err := os.Stat(env); err == nil {
			return env, nil
		}
	}
	for _, p := range sftpServerCandidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	if p, err := exec.LookPath("sftp-server"); err == nil {
		return p, nil
	}
	return "", errors.New("OpenSSH sftp-server binary not found on host")
}

// MountReverseSSHFS exports hostPath via local sftp-server piped into sshfs -o slave in FreeBSD.
// Requires fusefs_load and fusefs-sshfs in FreeBSD, and zero sshd/root setup on the Linux host.
func MountReverseSSHFS(ctx context.Context, inst *instance.InstanceConfig, paths instance.Paths, spec config.MountSpec) error {
	sftpBin, err := FindSFTPServer()
	if err != nil {
		return err
	}

	sftpCmd := exec.CommandContext(ctx, sftpBin, "-d", spec.HostPath)
	sftpOut, err := sftpCmd.StdoutPipe()
	if err != nil {
		return err
	}
	sftpIn, err := sftpCmd.StdinPipe()
	if err != nil {
		return err
	}

	sshfsOpts := []string{"slave", "follow_symlinks", "idmap=user"}
	if spec.ReadOnly {
		sshfsOpts = append(sshfsOpts, "ro")
	}
	remoteCmd := fmt.Sprintf(
		"mkdir -p %s && sshfs -f -o %s host:%s %s",
		sshutil.ShellQuote(spec.GuestPath),
		strings.Join(sshfsOpts, ","),
		sshutil.ShellQuote(spec.HostPath),
		sshutil.ShellQuote(spec.GuestPath),
	)

	opts := sshutil.DefaultOptions()
	sshArgs := sshutil.BaseArgs(inst, paths, opts)
	sshArgs = append(sshArgs, "-T", sshutil.Target(inst), remoteCmd)
	sshCmd := exec.CommandContext(ctx, "ssh", sshArgs...)
	sshOut, err := sshCmd.StdoutPipe()
	if err != nil {
		return err
	}
	sshIn, err := sshCmd.StdinPipe()
	if err != nil {
		return err
	}

	if err := sftpCmd.Start(); err != nil {
		return fmt.Errorf("start host sftp-server: %w", err)
	}
	if err := sshCmd.Start(); err != nil {
		_ = sftpCmd.Process.Kill()
		return fmt.Errorf("start guest sshfs: %w", err)
	}

	errCh := make(chan error, 2)
	go func() {
		_, cpErr := io.Copy(sshIn, sftpOut)
		_ = sshIn.Close()
		errCh <- cpErr
	}()
	go func() {
		_, cpErr := io.Copy(sftpIn, sshOut)
		_ = sftpIn.Close()
		errCh <- cpErr
	}()

	sshErr := sshCmd.Wait()
	_ = sftpCmd.Process.Kill()
	_ = sftpCmd.Wait()
	<-errCh
	<-errCh
	return sshErr
}

// UnmountGuest unmounts a guest directory cleanly inside FreeBSD.
func UnmountGuest(ctx context.Context, inst *instance.InstanceConfig, paths instance.Paths, guestPath string) error {
	cmd := fmt.Sprintf("umount %s 2>/dev/null || doas umount -f %s", sshutil.ShellQuote(guestPath), sshutil.ShellQuote(guestPath))
	out, err := sshutil.Output(ctx, inst, paths, cmd)
	if err != nil {
		return fmt.Errorf("umount %s failed: %w (%s)", guestPath, err, strings.TrimSpace(out))
	}
	return nil
}
