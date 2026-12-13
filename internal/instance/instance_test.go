package instance

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/ronancalloway/bsdctl/internal/config"
)

func TestValidateName(t *testing.T) {
	valid := []string{"default", "dev-01", "freebsd_test", "a"}
	for _, n := range valid {
		if err := ValidateName(n); err != nil {
			t.Errorf("ValidateName(%q) unexpected error: %v", n, err)
		}
	}
	invalid := []string{"", ".", "..", "../bad", "bad/name", "Upper", "-dash", "_under"}
	for _, n := range invalid {
		if err := ValidateName(n); err == nil {
			t.Errorf("ValidateName(%q) expected error, got nil", n)
		}
	}
}

func TestSaveLoadListAndLegacy(t *testing.T) {
	dataDir := t.TempDir()
	mgr := NewManager(dataDir, config.DefaultGlobalConfig())

	// Legacy instance with only disk.qcow2 (no instance.json) should load without mutating disk.
	legacyDir := filepath.Join(dataDir, "instances", "default")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "disk.qcow2"), []byte("dummy"), 0o644); err != nil {
		t.Fatal(err)
	}

	defCfg, _, err := mgr.Load("default")
	if err != nil {
		t.Fatalf("Load legacy default failed: %v", err)
	}
	if !defCfg.Legacy || defCfg.SSHPort != 2222 {
		t.Fatalf("unexpected legacy config: %+v", defCfg)
	}
	if _, err := os.Stat(filepath.Join(legacyDir, "instance.json")); !os.IsNotExist(err) {
		t.Fatalf("Load legacy default must not create instance.json")
	}

	// Regular instance CRUD.
	custom := &InstanceConfig{
		Name:         "lab",
		CreatedAt:    time.Now().UTC(),
		BackingImage: "/images/base.qcow2",
		CPUs:         4,
		MemoryMB:     4096,
		SSHPort:      2225,
		User:         "alice",
		UID:          1000,
		GUIMode:      "spice",
	}
	if err := mgr.Save(custom); err != nil {
		t.Fatalf("Save custom failed: %v", err)
	}
	loaded, _, err := mgr.Load("lab")
	if err != nil {
		t.Fatalf("Load custom failed: %v", err)
	}
	if loaded.CPUs != 4 || loaded.SSHPort != 2225 || loaded.User != "alice" || loaded.GUIMode != "spice" {
		t.Fatalf("loaded mismatch: %+v", loaded)
	}

	items, err := mgr.List()
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(items) != 2 || items[0].Name != "default" || items[1].Name != "lab" {
		t.Fatalf("unexpected list: %+v", items)
	}
}

func TestAllocateSSHPort(t *testing.T) {
	dataDir := t.TempDir()
	mgr := NewManager(dataDir, config.DefaultGlobalConfig())
	mgr.PortCheck = func(port int) bool {
		return port == 2223 // pretend 2223 is bound on host
	}
	if err := mgr.Save(&InstanceConfig{Name: "a", SSHPort: 2222}); err != nil {
		t.Fatal(err)
	}

	got, err := mgr.AllocateSSHPort()
	if err != nil {
		t.Fatalf("AllocateSSHPort failed: %v", err)
	}
	if got != 2224 {
		t.Fatalf("expected 2224 (skipping assigned 2222 and bound 2223), got %d", got)
	}
}

func TestCreateOverlayDiskMocked(t *testing.T) {
	dataDir := t.TempDir()
	backing := filepath.Join(dataDir, "base.qcow2")
	if err := os.WriteFile(backing, []byte("base"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(dataDir, config.DefaultGlobalConfig())
	var gotBin string
	var gotArgs []string
	mgr.RunCmd = func(name string, args ...string) ([]byte, error) {
		gotBin = name
		gotArgs = args
		return nil, nil
	}

	if err := mgr.CreateOverlayDisk("dev", backing, 30); err != nil {
		t.Fatalf("CreateOverlayDisk failed: %v", err)
	}

	wantDisk := mgr.Paths("dev").Disk
	wantArgs := []string{"create", "-f", "qcow2", "-F", "qcow2", "-b", backing, wantDisk, "30G"}
	if gotBin != "qemu-img" || !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Fatalf("got %s %v, want qemu-img %v", gotBin, gotArgs, wantArgs)
	}
}
