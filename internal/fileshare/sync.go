package fileshare

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/ronancalloway/bsdctl/internal/instance"
	"github.com/ronancalloway/bsdctl/internal/sshutil"
)

// SyncDirToGuest streams a host directory to guestDir via tar over SSH (no FUSE/NFS required).
func SyncDirToGuest(ctx context.Context, inst *instance.InstanceConfig, paths instance.Paths, hostDir, guestDir string, excludes []string) error {
	if _, err := os.Stat(hostDir); err != nil {
		return fmt.Errorf("source dir %s unavailable: %w", hostDir, err)
	}

	tarArgs := []string{"-C", hostDir}
	for _, ex := range excludes {
		tarArgs = append(tarArgs, "--exclude="+ex)
	}
	tarArgs = append(tarArgs, "-cf", "-", ".")
	tarCmd := exec.CommandContext(ctx, "tar", tarArgs...)

	sshArgs := sshutil.BaseArgs(inst, paths, sshutil.DefaultOptions())
	remoteCmd := fmt.Sprintf("mkdir -p %s && tar -xf - -C %s", sshutil.ShellQuote(guestDir), sshutil.ShellQuote(guestDir))
	sshArgs = append(sshArgs, "-T", sshutil.Target(inst), remoteCmd)
	sshCmd := exec.CommandContext(ctx, "ssh", sshArgs...)

	pipeReader, err := tarCmd.StdoutPipe()
	if err != nil {
		return err
	}
	sshCmd.Stdin = pipeReader

	var tarErrBuf, sshErrBuf bytes.Buffer
	tarCmd.Stderr = &tarErrBuf
	sshCmd.Stderr = &sshErrBuf

	if err := tarCmd.Start(); err != nil {
		return fmt.Errorf("start local tar: %w", err)
	}
	if err := sshCmd.Start(); err != nil {
		_ = tarCmd.Process.Kill()
		return fmt.Errorf("start remote tar: %w", err)
	}

	tarErr := tarCmd.Wait()
	sshErr := sshCmd.Wait()
	if tarErr != nil {
		return fmt.Errorf("local tar failed: %w (%s)", tarErr, strings.TrimSpace(tarErrBuf.String()))
	}
	if sshErr != nil {
		return fmt.Errorf("remote tar extract failed: %w (%s)", sshErr, strings.TrimSpace(sshErrBuf.String()))
	}
	return nil
}

// SyncDirFromGuest streams guestDir back to hostDir via tar over SSH.
func SyncDirFromGuest(ctx context.Context, inst *instance.InstanceConfig, paths instance.Paths, guestDir, hostDir string, excludes []string) error {
	if err := os.MkdirAll(hostDir, 0o755); err != nil {
		return err
	}

	var exFlags []string
	for _, ex := range excludes {
		exFlags = append(exFlags, "--exclude="+sshutil.ShellQuote(ex))
	}
	remoteCmd := fmt.Sprintf("tar -C %s %s -cf - .", sshutil.ShellQuote(guestDir), strings.Join(exFlags, " "))

	sshArgs := sshutil.BaseArgs(inst, paths, sshutil.DefaultOptions())
	sshArgs = append(sshArgs, "-T", sshutil.Target(inst), remoteCmd)
	sshCmd := exec.CommandContext(ctx, "ssh", sshArgs...)

	tarCmd := exec.CommandContext(ctx, "tar", "-xf", "-", "-C", hostDir)
	pipeReader, err := sshCmd.StdoutPipe()
	if err != nil {
		return err
	}
	tarCmd.Stdin = pipeReader

	var sshErrBuf, tarErrBuf bytes.Buffer
	sshCmd.Stderr = &sshErrBuf
	tarCmd.Stderr = &tarErrBuf

	if err := sshCmd.Start(); err != nil {
		return err
	}
	if err := tarCmd.Start(); err != nil {
		_ = sshCmd.Process.Kill()
		return err
	}

	sshErr := sshCmd.Wait()
	tarErr := tarCmd.Wait()
	if sshErr != nil {
		return fmt.Errorf("remote tar failed: %w (%s)", sshErr, strings.TrimSpace(sshErrBuf.String()))
	}
	if tarErr != nil {
		return fmt.Errorf("local tar extract failed: %w (%s)", tarErr, strings.TrimSpace(tarErrBuf.String()))
	}
	return nil
}
