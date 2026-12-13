package gui

import (
	"errors"
	"slices"
	"testing"

	"github.com/ronancalloway/bsdctl/internal/instance"
)

func TestBuildDesktopViewerCommand(t *testing.T) {
	inst := &instance.InstanceConfig{Name: "dev", SSHPort: 2223, GUIMode: "spice"}
	paths := instance.Paths{SpiceSock: "/tmp/spice.sock"}

	bin, args, err := BuildDesktopViewerCommand(inst, paths, func(file string) (string, error) {
		if file == "remote-viewer" {
			return "/usr/bin/remote-viewer", nil
		}
		return "", errors.New("not found")
	})
	if err != nil {
		t.Fatalf("spice viewer failed: %v", err)
	}
	if bin != "/usr/bin/remote-viewer" || !slices.Contains(args, "spice+unix:///tmp/spice.sock") || !slices.Contains(args, "--hotkeys=release-cursor=ctrl+alt") {
		t.Fatalf("unexpected viewer cmd: %s %v", bin, args)
	}

	inst.GUIMode = "none"
	if _, _, err := BuildDesktopViewerCommand(inst, paths, nil); err == nil {
		t.Fatalf("expected error for guiMode=none")
	}
}

func TestBuildSeamlessCommand(t *testing.T) {
	inst := &instance.InstanceConfig{Name: "default", User: "ronan", SSHPort: 2222}
	paths := instance.Paths{SSHControlSock: "/tmp/ctrl.sock"}
	stub := func(file string) (string, error) { return "/usr/bin/" + file, nil }

	bin, args, err := BuildSeamlessCommand(inst, paths, "xpra", []string{"alacritty"}, stub)
	if err != nil {
		t.Fatalf("xpra build failed: %v", err)
	}
	if bin != "/usr/bin/xpra" || !slices.Contains(args, "--start-child='alacritty'") {
		t.Fatalf("unexpected xpra cmd: %s %v", bin, args)
	}

	bin, args, err = BuildSeamlessCommand(inst, paths, "waypipe", []string{"foot"}, stub)
	if err != nil || bin != "/usr/bin/waypipe" || !slices.Contains(args, "ronan@127.0.0.1") {
		t.Fatalf("unexpected waypipe cmd: %s %v err=%v", bin, args, err)
	}
}

func TestBuildXwaylandAndXSession(t *testing.T) {
	opts := DefaultSessionOptions()
	args := BuildXwaylandArgs(15, "/tmp/xauth-15", opts)
	if !slices.Contains(args, ":15") || !slices.Contains(args, "-fullscreen") || !slices.Contains(args, "-host-grab") || !slices.Contains(args, "/tmp/xauth-15") {
		t.Fatalf("unexpected xwayland args: %v", args)
	}

	opts.Fullscreen = false
	opts.Geometry = "1280x720"
	winArgs := BuildXwaylandArgs(16, "", opts)
	if !slices.Contains(winArgs, "-geometry") || !slices.Contains(winArgs, "1280x720") || slices.Contains(winArgs, "-fullscreen") {
		t.Fatalf("unexpected windowed xwayland args: %v", winArgs)
	}

	desktop := RenderXSessionDesktop("/home/user/.local/bin/bsdctl", "default")
	if desktop == "" || !slices.Contains([]string{desktop}, desktop) {
		t.Fatalf("empty desktop entry")
	}
}
