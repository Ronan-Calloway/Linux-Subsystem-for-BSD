package qemu

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/ronancalloway/bsdctl/internal/instance"
)

// SendMonitorCommand sends a QEMU HMP monitor command over a UNIX socket and returns any output.
func SendMonitorCommand(sockPath, cmd string, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	conn, err := net.DialTimeout("unix", sockPath, timeout)
	if err != nil {
		return "", fmt.Errorf("dial monitor socket %s: %w", sockPath, err)
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(timeout))
	if !strings.HasSuffix(cmd, "\n") {
		cmd += "\n"
	}
	if _, err := io.WriteString(conn, cmd); err != nil {
		return "", fmt.Errorf("write monitor command: %w", err)
	}

	// Read briefly for banner/response without blocking on interactive prompt.
	_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	var buf bytes.Buffer
	tmp := make([]byte, 1024)
	for {
		n, readErr := conn.Read(tmp)
		if n > 0 {
			buf.Write(tmp[:n])
		}
		if readErr != nil {
			break
		}
	}
	return buf.String(), nil
}

// GracefulShutdown sends ACPI system_powerdown via monitor.sock, falling back to SIGTERM/SIGKILL.
func GracefulShutdown(paths instance.Paths, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	pid := instance.ReadPID(paths.PIDFile)
	if !instance.IsProcessAlive(pid) {
		CleanupStaleSockets(paths)
		_ = os.Remove(paths.PIDFile)
		return nil
	}

	if _, err := os.Stat(paths.MonitorSock); err == nil {
		_, _ = SendMonitorCommand(paths.MonitorSock, "system_powerdown", 2*time.Second)
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !instance.IsProcessAlive(pid) {
			CleanupStaleSockets(paths)
			_ = os.Remove(paths.PIDFile)
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}

	// Fallback: SIGTERM then SIGKILL.
	_ = syscall.Kill(pid, syscall.SIGTERM)
	termDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(termDeadline) {
		if !instance.IsProcessAlive(pid) {
			CleanupStaleSockets(paths)
			_ = os.Remove(paths.PIDFile)
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}

	_ = syscall.Kill(pid, syscall.SIGKILL)
	time.Sleep(200 * time.Millisecond)
	CleanupStaleSockets(paths)
	_ = os.Remove(paths.PIDFile)
	return nil
}

// ForceKill terminates the QEMU process immediately with SIGKILL and cleans runtime sockets.
func ForceKill(paths instance.Paths) error {
	pid := instance.ReadPID(paths.PIDFile)
	if instance.IsProcessAlive(pid) {
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			return err
		}
	}
	CleanupStaleSockets(paths)
	_ = os.Remove(paths.PIDFile)
	return nil
}

// CleanupStaleSockets removes old UNIX sockets before launching or after stopping QEMU.
func CleanupStaleSockets(paths instance.Paths) {
	for _, s := range []string{paths.MonitorSock, paths.SerialSock, paths.SpiceSock, paths.SSHControlSock} {
		if s != "" {
			_ = os.Remove(s)
		}
	}
}
