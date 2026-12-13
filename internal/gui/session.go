package gui

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ronancalloway/bsdctl/internal/instance"
	"github.com/ronancalloway/bsdctl/internal/sshutil"
)

// SessionOptions configures how a full FreeBSD i3 desktop session is presented on the host.
type SessionOptions struct {
	Mode       string // auto | xwayland | x11
	Fullscreen bool
	HostGrab   bool
	Geometry   string // used when Fullscreen is false (e.g. "1600x900")
}

// DefaultSessionOptions returns defaults for a seamless fullscreen desktop takeover.
func DefaultSessionOptions() SessionOptions {
	return SessionOptions{
		Mode:       "auto",
		Fullscreen: true,
		HostGrab:   true,
		Geometry:   "1600x900",
	}
}

// BuildXwaylandArgs constructs the command-line arguments for a rootful Xwayland display.
func BuildXwaylandArgs(dispNum int, authFile string, opts SessionOptions) []string {
	args := []string{
		fmt.Sprintf(":%d", dispNum),
		"-br",
		"-noreset",
		"+iglx",
	}
	if authFile != "" {
		args = append(args, "-auth", authFile)
	}
	if opts.Fullscreen {
		args = append(args, "-fullscreen")
	} else if opts.Geometry != "" {
		args = append(args, "-geometry", opts.Geometry)
	}
	if opts.HostGrab {
		args = append(args, "-host-grab")
	}
	return args
}

// RenderXSessionDesktop generates a Display Manager .desktop entry (for plasmalogin/SDDM/GDM).
func RenderXSessionDesktop(bsdctlBin, instanceName string) string {
	if instanceName == "" {
		instanceName = "default"
	}
	return fmt.Sprintf(`[Desktop Entry]
Name=FreeBSD i3 (%s)
Comment=Run FreeBSD %s i3 desktop directly on host Xorg via bsdctl
Exec=%s session --mode x11 %s
TryExec=%s
Type=Application
DesktopNames=i3
`, instanceName, instanceName, bsdctlBin, instanceName, bsdctlBin)
}

// LaunchSession runs FreeBSD's i3 desktop directly on the Linux host (either inside a Display Manager
// Xorg session or via a fullscreen rootful Xwayland server on top of a running Wayland desktop).
func LaunchSession(ctx context.Context, inst *instance.InstanceConfig, paths instance.Paths, opts SessionOptions) error {
	mode := opts.Mode
	if mode == "" || mode == "auto" {
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			mode = "xwayland"
		} else if os.Getenv("DISPLAY") != "" {
			mode = "x11"
		} else {
			return errors.New("neither WAYLAND_DISPLAY nor DISPLAY is set")
		}
	}

	if mode == "x11" {
		defer cleanupDMX11Environment()
	}

	sshEnv := os.Environ()
	var xwCmd *exec.Cmd
	var authFile string

	if mode == "xwayland" {
		if _, err := exec.LookPath("Xwayland"); err != nil {
			return errors.New("Xwayland not found on host")
		}
		dispNum, err := findFreeXDisplay(12, 60)
		if err != nil {
			return err
		}
		authFile, err = createXauthCookie(dispNum)
		if err != nil {
			return fmt.Errorf("create xauth cookie: %w", err)
		}
		defer os.Remove(authFile)

		xwArgs := BuildXwaylandArgs(dispNum, authFile, opts)
		xwCmd = exec.CommandContext(ctx, "Xwayland", xwArgs...)
		xwCmd.Stderr = os.Stderr
		if err := xwCmd.Start(); err != nil {
			return fmt.Errorf("start Xwayland: %w", err)
		}
		defer func() {
			if xwCmd.Process != nil {
				_ = xwCmd.Process.Kill()
				_, _ = xwCmd.Process.Wait()
			}
		}()

		sockPath := fmt.Sprintf("/tmp/.X11-unix/X%d", dispNum)
		if err := waitForFile(ctx, sockPath, 5*time.Second); err != nil {
			return fmt.Errorf("Xwayland did not become ready on :%d: %w", dispNum, err)
		}

		sshEnv = setEnv(sshEnv, "DISPLAY", fmt.Sprintf(":%d", dispNum))
		sshEnv = setEnv(sshEnv, "XAUTHORITY", authFile)
	}

	sshOpts := sshutil.DefaultOptions()
	sshOpts.ForwardX11 = true
	sshOpts.DisableControlMaster = true
	args := sshutil.BaseArgs(inst, paths, sshOpts)
	remoteCmd := `env BSDCTL_SESSION=1 sh -c 'i3 -c "$HOME/.config/i3/config"; rc=$?; pkill -x polybar dunst >/dev/null 2>&1 || true; echo "__BSDCTL_SESSION_EXIT__:$rc"; exit $rc'`
	args = append(args, sshutil.Target(inst), remoteCmd)

	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Env = sshEnv
	cmd.Stdin = os.Stdin
	var stderrOut io.Writer = os.Stderr
	if paths.Dir != "" {
		logPath := filepath.Join(paths.Dir, "session.log")
		if f, logErr := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); logErr == nil {
			defer f.Close()
			_, _ = fmt.Fprintf(f, "=== session start (%s, mode=%s) ===\n", time.Now().Format(time.RFC3339), mode)
			stderrOut = io.MultiWriter(os.Stderr, f)
		}
	}
	cmd.Stderr = stderrOut

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	exitCode := 0
	exitSeen := false
	scanner := bufio.NewScanner(stdoutPipe)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "__BSDCTL_SESSION_EXIT__:") {
			if parsed, convErr := strconv.Atoi(strings.TrimPrefix(line, "__BSDCTL_SESSION_EXIT__:")); convErr == nil {
				exitCode = parsed
			}
			exitSeen = true
			break
		}
		fmt.Fprintln(os.Stdout, line)
	}

	if exitSeen && mode == "xwayland" && xwCmd != nil && xwCmd.Process != nil {
		_ = xwCmd.Process.Kill()
	}
	if exitSeen && cmd.Process != nil {
		// Give SSH a short moment to close naturally before forcing termination if X11 clients lingered.
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case waitErr := <-done:
			if exitCode != 0 && waitErr != nil {
				return waitErr
			}
			return nil
		case <-time.After(400 * time.Millisecond):
			_ = cmd.Process.Kill()
			<-done
			if exitCode != 0 {
				return fmt.Errorf("session exited with status %d", exitCode)
			}
			return nil
		}
	}
	return cmd.Wait()
}

func findFreeXDisplay(start, end int) (int, error) {
	for d := start; d <= end; d++ {
		sock := fmt.Sprintf("/tmp/.X11-unix/X%d", d)
		lock := fmt.Sprintf("/tmp/.X%d-lock", d)
		if _, err := os.Stat(sock); errors.Is(err, os.ErrNotExist) {
			if _, lerr := os.Stat(lock); errors.Is(lerr, os.ErrNotExist) {
				return d, nil
			}
		}
	}
	return 0, fmt.Errorf("no free X display found between :%d and :%d", start, end)
}

func createXauthCookie(dispNum int) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	cookie := hex.EncodeToString(raw[:])

	tmp, err := os.CreateTemp("", "bsdctl-xauth-*")
	if err != nil {
		return "", err
	}
	authPath := tmp.Name()
	_ = tmp.Close()

	cmd := exec.Command("xauth", "-f", authPath, "add", ":"+strconv.Itoa(dispNum), ".", cookie)
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.Remove(authPath)
		return "", fmt.Errorf("xauth failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return authPath, nil
}

func waitForFile(ctx context.Context, path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for %s", filepath.Base(path))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func setEnv(env []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, e := range env {
		if !strings.HasPrefix(e, prefix) {
			out = append(out, e)
		}
	}
	return append(out, prefix+val)
}

func cleanupDMX11Environment() {
	_ = exec.Command("systemctl", "--user", "unset-environment",
		"DISPLAY", "XAUTHORITY", "XDG_SESSION_TYPE", "XDG_CURRENT_DESKTOP", "DESKTOP_SESSION",
	).Run()
}
