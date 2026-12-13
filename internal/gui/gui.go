// Package gui implements Option A (Full FreeBSD Desktop Window via SPICE/GTK/VNC)
// and Option B (Seamless WSLg-style single apps via Xpra/Waypipe/X11).
package gui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/ronancalloway/bsdctl/internal/instance"
	"github.com/ronancalloway/bsdctl/internal/sshutil"
)

// LookPathFunc allows unit tests to stub binary resolution.
type LookPathFunc func(file string) (string, error)

// BuildDesktopViewerCommand determines the host viewer binary and args for inst.GUIMode.
func BuildDesktopViewerCommand(inst *instance.InstanceConfig, paths instance.Paths, lookPath LookPathFunc) (string, []string, error) {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	switch inst.GUIMode {
	case "spice":
		if bin, err := lookPath("remote-viewer"); err == nil {
			return bin, []string{"--hotkeys=release-cursor=ctrl+alt", fmt.Sprintf("spice+unix://%s", paths.SpiceSock)}, nil
		}
		if bin, err := lookPath("spicy"); err == nil {
			return bin, []string{fmt.Sprintf("--uri=spice+unix://%s", paths.SpiceSock)}, nil
		}
		return "", nil, errors.New("no SPICE viewer found (install 'virt-viewer' for remote-viewer or 'spice-gtk' for spicy)")
	case "vnc":
		disp := 0
		if inst.SSHPort >= instance.BaseSSHPort {
			disp = inst.SSHPort - instance.BaseSSHPort
		}
		target := fmt.Sprintf("127.0.0.1:%d", 5900+disp)
		if bin, err := lookPath("vncviewer"); err == nil {
			return bin, []string{target}, nil
		}
		if bin, err := lookPath("remote-viewer"); err == nil {
			return bin, []string{"vnc://" + target}, nil
		}
		return "", nil, fmt.Errorf("no VNC viewer found; connect manually to %s", target)
	case "gtk":
		return "", nil, errors.New("instance uses GTK mode: QEMU displays its window directly when started")
	default:
		return "", nil, fmt.Errorf("instance %q has guiMode=%q (start it with '--gui spice', '--gui gtk', or '--gui vnc')", inst.Name, inst.GUIMode)
	}
}

// LaunchDesktop opens Option A (full desktop window) and optionally starts Xorg/i3 inside FreeBSD.
func LaunchDesktop(ctx context.Context, inst *instance.InstanceConfig, paths instance.Paths, startX bool) error {
	if startX {
		startCmd := "pgrep -x Xorg >/dev/null 2>&1 || (daemon -f sh -c 'exec startx >/tmp/bsdctl-xorg.log 2>&1' && sleep 2)"
		if _, err := sshutil.Output(ctx, inst, paths, startCmd); err != nil {
			return fmt.Errorf("failed to trigger startx in guest: %w", err)
		}
	}

	bin, args, err := BuildDesktopViewerCommand(inst, paths, exec.LookPath)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// BuildSeamlessCommand constructs Option B (WSLg-style single app) command line for the Linux host.
func BuildSeamlessCommand(inst *instance.InstanceConfig, paths instance.Paths, backend string, appArgs []string, lookPath LookPathFunc) (string, []string, error) {
	if len(appArgs) == 0 {
		return "", nil, errors.New("application command cannot be empty")
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if backend == "" {
		backend = "xpra"
	}

	port := inst.SSHPort
	if port <= 0 {
		port = instance.BaseSSHPort
	}

	var quotedParts []string
	for _, a := range appArgs {
		quotedParts = append(quotedParts, sshutil.ShellQuote(a))
	}
	childCmd := strings.Join(quotedParts, " ")

	sshTransport := fmt.Sprintf("ssh -p %d -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR", port)

	switch backend {
	case "xpra":
		bin, err := lookPath("xpra")
		if err != nil {
			return "", nil, errors.New("xpra not found on host (install 'xpra' on host and guest, or use '--backend x11')")
		}
		uri := fmt.Sprintf("ssh://%s@127.0.0.1:%d", inst.User, port)
		args := []string{
			"start",
			uri,
			"--ssh=" + sshTransport,
			"--exit-with-children",
			"--start-child=" + childCmd,
		}
		return bin, args, nil
	case "waypipe":
		bin, err := lookPath("waypipe")
		if err != nil {
			return "", nil, errors.New("waypipe not found on host (install 'waypipe' on host and guest, or use '--backend xpra')")
		}
		args := []string{
			"ssh",
			"-p", strconv.Itoa(port),
			"-o", "StrictHostKeyChecking=no",
			"-o", "UserKnownHostsFile=/dev/null",
			"-o", "LogLevel=ERROR",
			sshutil.Target(inst),
			childCmd,
		}
		return bin, args, nil
	case "x11":
		bin, err := lookPath("ssh")
		if err != nil {
			return "", nil, err
		}
		opts := sshutil.DefaultOptions()
		opts.ForwardX11 = true
		opts.DisableControlMaster = true
		args := sshutil.BaseArgs(inst, paths, opts)
		args = append(args, sshutil.Target(inst), childCmd)
		return bin, args, nil
	default:
		return "", nil, fmt.Errorf("unsupported seamless GUI backend %q (expected xpra, waypipe, or x11)", backend)
	}
}

// LaunchSeamlessApp runs a single FreeBSD GUI application seamlessly on the Linux host desktop.
func LaunchSeamlessApp(ctx context.Context, inst *instance.InstanceConfig, paths instance.Paths, backend string, appArgs []string) error {
	bin, args, err := BuildSeamlessCommand(inst, paths, backend, appArgs, exec.LookPath)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
