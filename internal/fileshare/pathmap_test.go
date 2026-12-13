package fileshare

import (
	"testing"

	"github.com/ronancalloway/bsdctl/internal/config"
)

func TestMapHostToGuest(t *testing.T) {
	mounts := []config.MountSpec{
		{HostPath: "/home/alice", GuestPath: "/mnt/host/home"},
		{HostPath: "/home/alice/Documents/Proyek", GuestPath: "/home/alice/proyek"},
	}

	got, ok := MapHostToGuest("/home/alice/Documents/Proyek/bsdctl", mounts)
	if !ok || got != "/home/alice/proyek/bsdctl" {
		t.Fatalf("longest prefix failed: ok=%v got=%q", ok, got)
	}

	exact, ok := MapHostToGuest("/home/alice/Documents/Proyek", mounts)
	if !ok || exact != "/home/alice/proyek" {
		t.Fatalf("exact match failed: ok=%v got=%q", ok, exact)
	}

	// Ensure /home/alice2 does NOT match /home/alice.
	if _, ok := MapHostToGuest("/home/alice2/work", mounts); ok {
		t.Fatalf("sibling directory must not match prefix")
	}

	if _, ok := MapHostToGuest("/etc/ssh", mounts); ok {
		t.Fatalf("unmatched path should return false")
	}
}
