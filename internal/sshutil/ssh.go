// Package sshutil wraps OpenSSH for multiplexed shell, exec, scp, and dynamic port-forwarding.
package sshutil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ronancalloway/bsdctl/internal/instance"
)

// Options customizes SSH command generation.
type Options struct {
	IdentityFile         string
	ConnectTimeout       time.Duration
	ControlPersist       string
	DisableControlMaster bool
	DisablePubkeyAuth    bool
	ForwardX11           bool
}

// DefaultOptions returns standard fast-multiplexed SSH settings for local VMs.
func DefaultOptions() Options {
	return Options{
		ConnectTimeout: 5 * time.Second,
		ControlPersist: "10m",
	}
}

// ShellQuote escapes an arbitrary string for safe single-quoted inclusion in POSIX sh.
func ShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Target returns user@127.0.0.1 for the instance.
func Target(inst *instance.InstanceConfig) string {
	user := inst.User
	if user == "" {
		user = "root"
	}
	return user + "@127.0.0.1"
}

// BaseArgs builds common OpenSSH flags (without target or command).
func BaseArgs(inst *instance.InstanceConfig, paths instance.Paths, opts Options) []string {
	timeoutSec := int(opts.ConnectTimeout.Seconds())
	if timeoutSec <= 0 {
		timeoutSec = 5
	}
	persist := opts.ControlPersist
	if persist == "" {
		persist = "10m"
	}
	port := inst.SSHPort
	if port <= 0 {
		port = instance.BaseSSHPort
	}

	args := []string{
		"-p", strconv.Itoa(port),
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "LogLevel=ERROR",
		"-o", fmt.Sprintf("ConnectTimeout=%d", timeoutSec),
	}

	if opts.IdentityFile != "" {
		args = append(args, "-i", opts.IdentityFile)
	}
	if opts.DisablePubkeyAuth {
		args = append(args, "-o", "PubkeyAuthentication=no")
	}
	if opts.ForwardX11 {
		args = append(args, "-Y")
	}

	if !opts.DisableControlMaster && !opts.DisablePubkeyAuth && paths.SSHControlSock != "" {
		ctrlPath := shortControlPath(paths.SSHControlSock)
		args = append(args,
			"-o", "ControlMaster=auto",
			"-o", "ControlPath="+ctrlPath,
			"-o", "ControlPersist="+persist,
		)
	}
	return args
}

// shortControlPath respects the ~104-108 byte UNIX socket path limit if paths are deeply nested.
func shortControlPath(preferred string) string {
	if len(preferred) <= 95 {
		return preferred
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("bsdctl-%s.sock", filepath.Base(filepath.Dir(preferred))))
}

// WaitReady blocks until the instance SSH port accepts an authenticated SSH command or ctx expires.
func WaitReady(ctx context.Context, inst *instance.InstanceConfig, paths instance.Paths, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	addr := fmt.Sprintf("127.0.0.1:%d", inst.SSHPort)
	opts := DefaultOptions()
	opts.ConnectTimeout = 2 * time.Second
	opts.DisableControlMaster = true

	for {
		if ctx.Err() != nil {
			return fmt.Errorf("timed out waiting for SSH on %s: %w", addr, ctx.Err())
		}

		args := BaseArgs(inst, paths, opts)
		args = append(args, "-o", "BatchMode=yes", Target(inst), "true")
		cmd := exec.CommandContext(ctx, "ssh", args...)
		if err := cmd.Run(); err == nil {
			return nil
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for SSH on %s: %w", addr, ctx.Err())
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

// BuildRemoteCommand wraps command arguments with an optional CWD change.
func BuildRemoteCommand(guestCWD string, cmdArgs []string) string {
	var quoted []string
	for _, a := range cmdArgs {
		quoted = append(quoted, ShellQuote(a))
	}
	cmdStr := strings.Join(quoted, " ")
	if guestCWD != "" {
		return fmt.Sprintf("cd %s 2>/dev/null || true; %s", ShellQuote(guestCWD), cmdStr)
	}
	return cmdStr
}

// ShellArgs constructs the OpenSSH argument list for an interactive shell.
func ShellArgs(inst *instance.InstanceConfig, paths instance.Paths, guestCWD string, requirePassword bool) []string {
	opts := DefaultOptions()
	if requirePassword {
		opts.DisablePubkeyAuth = true
		opts.DisableControlMaster = true
	}
	args := BaseArgs(inst, paths, opts)
	args = append(args, "-t", Target(inst))
	if guestCWD != "" {
		args = append(args, fmt.Sprintf("cd %s 2>/dev/null || true; exec ${SHELL:-/bin/sh} -l", ShellQuote(guestCWD)))
	}
	return args
}

// Shell opens an interactive login shell on the guest, optionally inside guestCWD.
func Shell(inst *instance.InstanceConfig, paths instance.Paths, guestCWD string, requirePassword bool) error {
	args := ShellArgs(inst, paths, guestCWD, requirePassword)
	cmd := exec.Command("ssh", args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// Exec executes cmdArgs inside the guest with stdin/stdout/stderr attached and returns the exit code.
func Exec(inst *instance.InstanceConfig, paths instance.Paths, guestCWD string, cmdArgs []string, forceTTY bool) (int, error) {
	if len(cmdArgs) == 0 {
		return 1, errors.New("no command specified")
	}
	args := BaseArgs(inst, paths, DefaultOptions())
	if forceTTY || isStdinTTY() {
		args = append(args, "-t")
	}
	args = append(args, Target(inst), BuildRemoteCommand(guestCWD, cmdArgs))

	cmd := exec.Command("ssh", args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), err
	}
	return 1, err
}

// Output runs a non-interactive remote command and returns trimmed stdout+stderr.
func Output(ctx context.Context, inst *instance.InstanceConfig, paths instance.Paths, remoteCmd string) (string, error) {
	opts := DefaultOptions()
	args := BaseArgs(inst, paths, opts)
	args = append(args, "-o", "BatchMode=yes", Target(inst), remoteCmd)
	cmd := exec.CommandContext(ctx, "ssh", args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

func isStdinTTY() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// StartControlMaster launches a dedicated background SSH ControlMaster connection for hostagent.
func StartControlMaster(ctx context.Context, inst *instance.InstanceConfig, paths instance.Paths) (*exec.Cmd, error) {
	ctrlPath := shortControlPath(paths.SSHControlSock)
	_ = os.MkdirAll(filepath.Dir(ctrlPath), 0o755)
	_ = os.Remove(ctrlPath)

	opts := DefaultOptions()
	opts.DisableControlMaster = true
	args := BaseArgs(inst, paths, opts)
	args = append(args,
		"-N", "-M",
		"-S", ctrlPath,
		"-o", "ExitOnForwardFailure=no",
		"-o", "ServerAliveInterval=10",
		"-o", "ServerAliveCountMax=3",
		Target(inst),
	)

	cmd := exec.CommandContext(ctx, "ssh", args...)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start ssh control master: %w", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ctrlPath); err == nil {
			return cmd, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return cmd, nil
}

// BuildControlForwardArgs builds the SSH ControlMaster -O forward/cancel argument slice.
func BuildControlForwardArgs(inst *instance.InstanceConfig, paths instance.Paths, op string, hostPort int, guestAddr string, guestPort int) []string {
	if guestAddr == "" {
		guestAddr = "127.0.0.1"
	}
	ctrlPath := shortControlPath(paths.SSHControlSock)
	return []string{
		"-S", ctrlPath,
		"-O", op,
		"-L", fmt.Sprintf("127.0.0.1:%d:%s:%d", hostPort, guestAddr, guestPort),
		Target(inst),
	}
}

// ForwardPort dynamically adds a local TCP forward on an active ControlMaster to guest 127.0.0.1.
func ForwardPort(inst *instance.InstanceConfig, paths instance.Paths, hostPort, guestPort int) error {
	return ForwardPortAddr(inst, paths, hostPort, "127.0.0.1", guestPort)
}

// ForwardPortAddr dynamically adds a local TCP forward on an active ControlMaster to guestAddr:guestPort.
func ForwardPortAddr(inst *instance.InstanceConfig, paths instance.Paths, hostPort int, guestAddr string, guestPort int) error {
	args := BuildControlForwardArgs(inst, paths, "forward", hostPort, guestAddr, guestPort)
	out, err := exec.Command("ssh", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ssh forward %d->%s:%d failed: %w (%s)", hostPort, guestAddr, guestPort, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// CancelPort removes a previously forwarded local TCP port from an active ControlMaster.
func CancelPort(inst *instance.InstanceConfig, paths instance.Paths, hostPort, guestPort int) error {
	return CancelPortAddr(inst, paths, hostPort, "127.0.0.1", guestPort)
}

// CancelPortAddr removes a previously forwarded local TCP port targeting guestAddr:guestPort.
func CancelPortAddr(inst *instance.InstanceConfig, paths instance.Paths, hostPort int, guestAddr string, guestPort int) error {
	args := BuildControlForwardArgs(inst, paths, "cancel", hostPort, guestAddr, guestPort)
	out, err := exec.Command("ssh", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ssh cancel forward %d->%s:%d failed: %w (%s)", hostPort, guestAddr, guestPort, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// CopyFile transfers a local file to remotePath on the guest via scp.
func CopyFile(inst *instance.InstanceConfig, paths instance.Paths, localPath, remotePath string) error {
	opts := DefaultOptions()
	port := inst.SSHPort
	if port <= 0 {
		port = instance.BaseSSHPort
	}
	args := []string{
		"-P", strconv.Itoa(port),
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "LogLevel=ERROR",
		"-o", "ConnectTimeout=5",
	}
	if !opts.DisableControlMaster && paths.SSHControlSock != "" {
		args = append(args, "-o", "ControlMaster=auto", "-o", "ControlPath="+shortControlPath(paths.SSHControlSock))
	}
	args = append(args, localPath, fmt.Sprintf("%s:%s", Target(inst), remotePath))
	out, err := exec.Command("scp", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("scp %s -> %s failed: %w (%s)", localPath, remotePath, err, strings.TrimSpace(string(out)))
	}
	return nil
}
