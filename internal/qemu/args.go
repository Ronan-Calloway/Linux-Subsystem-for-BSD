// Package qemu builds QEMU/KVM command lines and communicates with QEMU monitor sockets.
package qemu

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/ronancalloway/bsdctl/internal/instance"
)

// StartOptions customizes QEMU launch parameters for an instance.
type StartOptions struct {
	GUIMode      string // none | spice | gtk | vnc
	AudioBackend string // pa | pipewire | none
	AttachCIData bool
	Daemon       bool
	VNCDisplay   int
	ExtraArgs    []string
}

// BuildArgs constructs the qemu-system-x86_64 argument list for inst.
func BuildArgs(inst *instance.InstanceConfig, paths instance.Paths, opts StartOptions) []string {
	guiMode := opts.GUIMode
	if guiMode == "" {
		guiMode = inst.GUIMode
	}
	if guiMode == "" {
		guiMode = "none"
	}

	audioBackend := opts.AudioBackend
	if audioBackend == "" {
		audioBackend = inst.AudioBackend
	}

	cpus := inst.CPUs
	if cpus <= 0 {
		cpus = 2
	}
	mem := inst.MemoryMB
	if mem <= 0 {
		mem = 2048
	}
	sshPort := inst.SSHPort
	if sshPort <= 0 {
		sshPort = instance.BaseSSHPort
	}

	args := []string{
		"-name", fmt.Sprintf("bsdctl-%s", inst.Name),
		"-machine", "q35,accel=kvm",
		"-cpu", "host",
		"-m", fmt.Sprintf("%d", mem),
		"-smp", fmt.Sprintf("%d", cpus),
		"-drive", fmt.Sprintf("file=%s,if=virtio,format=qcow2,discard=unmap", paths.Disk),
		"-netdev", fmt.Sprintf("user,id=net0,hostfwd=tcp:127.0.0.1:%d-:22", sshPort),
		"-device", "virtio-net-pci,netdev=net0",
		"-device", "virtio-rng-pci",
		"-device", "virtio-balloon-pci,free-page-reporting=on",
		"-pidfile", paths.PIDFile,
		"-serial", fmt.Sprintf("unix:%s,server,nowait", paths.SerialSock),
		"-monitor", fmt.Sprintf("unix:%s,server,nowait", paths.MonitorSock),
	}

	if opts.AttachCIData && paths.CIDataISO != "" {
		args = append(args, "-cdrom", paths.CIDataISO)
	}

	switch guiMode {
	case "spice":
		args = append(args,
			"-device", "qxl-vga",
			"-spice", fmt.Sprintf("unix=on,addr=%s,disable-ticketing=on", paths.SpiceSock),
			"-device", "virtio-serial-pci",
			"-chardev", "spicevmc,id=vdagent,name=vdagent",
			"-device", "virtserialport,chardev=vdagent,name=com.redhat.spice.0",
		)
	case "gtk":
		args = append(args,
			"-device", "virtio-vga",
			"-display", "gtk",
		)
	case "vnc":
		disp := opts.VNCDisplay
		if disp <= 0 && sshPort >= instance.BaseSSHPort {
			disp = sshPort - instance.BaseSSHPort
		}
		args = append(args,
			"-device", "virtio-vga",
			"-vnc", fmt.Sprintf("127.0.0.1:%d", disp),
		)
	default:
		args = append(args, "-display", "none")
	}

	if guiMode != "none" && audioBackend != "" && audioBackend != "none" {
		args = append(args,
			"-audiodev", fmt.Sprintf("%s,id=snd0", audioBackend),
			"-device", "ich9-intel-hda",
			"-device", "hda-duplex,audiodev=snd0",
		)
	}

	if opts.Daemon && guiMode != "gtk" {
		args = append(args, "-daemonize", "-D", paths.QEMULog)
	}

	if len(opts.ExtraArgs) > 0 {
		args = append(args, opts.ExtraArgs...)
	}
	return args
}

// Start launches QEMU for an instance, cleaning stale sockets beforehand.
func Start(inst *instance.InstanceConfig, paths instance.Paths, opts StartOptions) error {
	if _, err := os.Stat(paths.Disk); err != nil {
		return fmt.Errorf("instance disk %s missing: %w", paths.Disk, err)
	}
	CleanupStaleSockets(paths)
	args := BuildArgs(inst, paths, opts)
	cmd := exec.Command("qemu-system-x86_64", args...)

	guiMode := opts.GUIMode
	if guiMode == "" {
		guiMode = inst.GUIMode
	}
	if opts.Daemon && guiMode == "gtk" {
		// GTK display cannot use -daemonize; detach process into its own session.
		logFile, err := os.OpenFile(paths.QEMULog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err == nil {
			cmd.Stdout = logFile
			cmd.Stderr = logFile
			defer logFile.Close()
		}
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("failed to start qemu-system-x86_64 (gtk): %w", err)
		}
		return cmd.Process.Release()
	}

	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("qemu-system-x86_64 failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}
