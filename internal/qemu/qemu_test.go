package qemu

import (
	"bufio"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ronancalloway/bsdctl/internal/instance"
)

func sampleInstanceAndPaths() (*instance.InstanceConfig, instance.Paths) {
	inst := &instance.InstanceConfig{
		Name:         "dev",
		CPUs:         4,
		MemoryMB:     4096,
		SSHPort:      2223,
		GUIMode:      "none",
		AudioBackend: "pa",
	}
	paths := instance.Paths{
		Dir:         "/tmp/bsdctl-test/dev",
		Disk:        "/tmp/bsdctl-test/dev/disk.qcow2",
		PIDFile:     "/tmp/bsdctl-test/dev/qemu.pid",
		QEMULog:     "/tmp/bsdctl-test/dev/qemu.log",
		MonitorSock: "/tmp/bsdctl-test/dev/monitor.sock",
		SerialSock:  "/tmp/bsdctl-test/dev/serial.sock",
		SpiceSock:   "/tmp/bsdctl-test/dev/spice.sock",
		CIDataISO:   "/tmp/bsdctl-test/dev/cidata.iso",
	}
	return inst, paths
}

func TestBuildArgsModes(t *testing.T) {
	inst, paths := sampleInstanceAndPaths()

	headless := BuildArgs(inst, paths, StartOptions{Daemon: true})
	joined := strings.Join(headless, " ")
	for _, mustContain := range []string{
		"-machine q35,accel=kvm",
		"-cpu host",
		"hostfwd=tcp:127.0.0.1:2223-:22",
		"discard=unmap",
		"-device virtio-rng-pci",
		"-device virtio-balloon-pci,free-page-reporting=on",
		"-display none",
		"-daemonize",
	} {
		if !strings.Contains(joined, mustContain) {
			t.Errorf("headless args missing %q in %q", mustContain, joined)
		}
	}

	spice := BuildArgs(inst, paths, StartOptions{GUIMode: "spice", Daemon: true, AttachCIData: true})
	spiceJoined := strings.Join(spice, " ")
	for _, mustContain := range []string{
		"-device qxl-vga",
		"-spice unix=on,addr=/tmp/bsdctl-test/dev/spice.sock,disable-ticketing=on",
		"-audiodev pa,id=snd0",
		"-cdrom /tmp/bsdctl-test/dev/cidata.iso",
		"-daemonize",
	} {
		if !strings.Contains(spiceJoined, mustContain) {
			t.Errorf("spice args missing %q in %q", mustContain, spiceJoined)
		}
	}

	gtk := BuildArgs(inst, paths, StartOptions{GUIMode: "gtk", Daemon: true})
	if slices.Contains(gtk, "-daemonize") {
		t.Errorf("gtk mode must not include -daemonize flag")
	}
	if !slices.Contains(gtk, "gtk") {
		t.Errorf("gtk mode missing gtk display argument")
	}

	vnc := BuildArgs(inst, paths, StartOptions{GUIMode: "vnc", Daemon: true})
	if !slices.Contains(vnc, "127.0.0.1:1") {
		t.Errorf("expected VNC display 127.0.0.1:1 for SSHPort 2223, got %v", vnc)
	}
}

func TestSendMonitorCommandMockUnix(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "monitor.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	receivedCh := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("QEMU 9.0 monitor\n"))
		line, _ := bufio.NewReader(conn).ReadString('\n')
		receivedCh <- strings.TrimSpace(line)
		_, _ = conn.Write([]byte("(qemu) ok\n"))
	}()

	out, err := SendMonitorCommand(sock, "system_powerdown", 2*time.Second)
	if err != nil {
		t.Fatalf("SendMonitorCommand failed: %v", err)
	}
	if !strings.Contains(out, "QEMU") {
		t.Errorf("expected monitor output, got %q", out)
	}
	select {
	case got := <-receivedCh:
		if got != "system_powerdown" {
			t.Errorf("monitor received %q, want system_powerdown", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for monitor server receipt")
	}
}
