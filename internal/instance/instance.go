// Package instance manages FreeBSD VM instance metadata, paths, ports, and qcow2 overlays.
package instance

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ronancalloway/bsdctl/internal/config"
)

const BaseSSHPort = 2222

// InstanceConfig describes a single FreeBSD VM instance persisted in instance.json.
type InstanceConfig struct {
	Name            string             `json:"name"`
	CreatedAt       time.Time          `json:"createdAt"`
	BackingImage    string             `json:"backingImage"`
	CPUs            int                `json:"cpus"`
	MemoryMB        int                `json:"memoryMB"`
	SSHPort         int                `json:"sshPort"`
	User            string             `json:"user"`
	UID             int                `json:"uid"`
	GUIMode         string             `json:"guiMode"`      // none | spice | gtk | vnc
	AudioBackend    string             `json:"audioBackend"` // pa | pipewire | none
	Mounts          []config.MountSpec `json:"mounts,omitempty"`
	AutoPortForward bool               `json:"autoPortForward"`
	Provisioned     bool               `json:"provisioned"`
	Legacy          bool               `json:"-"`
}

// Paths holds all filesystem paths associated with an instance directory.
type Paths struct {
	Dir            string
	ConfigFile     string
	Disk           string
	PIDFile        string
	QEMULog        string
	MonitorSock    string
	SerialSock     string
	SpiceSock      string
	HostAgentPID   string
	HostAgentSock  string
	HostAgentLog   string
	SSHControlSock string
	CIDataISO      string
}

// CmdRunner runs external commands; injectable for unit tests.
type CmdRunner func(name string, args ...string) ([]byte, error)

func defaultCmdRunner(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

// Manager performs CRUD and state inspection across instances under DataDir/instances.
type Manager struct {
	DataDir   string
	Config    config.GlobalConfig
	RunCmd    CmdRunner
	PortCheck func(port int) bool // returns true if port is already in use
}

// NewManager creates a Manager rooted at dataDir.
func NewManager(dataDir string, cfg config.GlobalConfig) *Manager {
	return &Manager{
		DataDir:   dataDir,
		Config:    cfg,
		RunCmd:    defaultCmdRunner,
		PortCheck: isTCPPortBound,
	}
}

// InstancesDir returns <DataDir>/instances.
func (m *Manager) InstancesDir() string {
	return filepath.Join(m.DataDir, "instances")
}

// Paths returns all paths for a given instance name.
func (m *Manager) Paths(name string) Paths {
	dir := filepath.Join(m.InstancesDir(), name)
	return Paths{
		Dir:            dir,
		ConfigFile:     filepath.Join(dir, "instance.json"),
		Disk:           filepath.Join(dir, "disk.qcow2"),
		PIDFile:        filepath.Join(dir, "qemu.pid"),
		QEMULog:        filepath.Join(dir, "qemu.log"),
		MonitorSock:    filepath.Join(dir, "monitor.sock"),
		SerialSock:     filepath.Join(dir, "serial.sock"),
		SpiceSock:      filepath.Join(dir, "spice.sock"),
		HostAgentPID:   filepath.Join(dir, "hostagent.pid"),
		HostAgentSock:  filepath.Join(dir, "hostagent.sock"),
		HostAgentLog:   filepath.Join(dir, "hostagent.log"),
		SSHControlSock: filepath.Join(dir, "ssh_control.sock"),
		CIDataISO:      filepath.Join(dir, "cidata.iso"),
	}
}

// ValidateName ensures an instance name is safe and valid as a directory name.
func ValidateName(name string) error {
	if name == "" {
		return errors.New("instance name cannot be empty")
	}
	if len(name) > 63 {
		return errors.New("instance name cannot exceed 63 characters")
	}
	if name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("invalid instance name %q", name)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		isSep := c == '-' || c == '_'
		if i == 0 && !isLower && !isDigit {
			return fmt.Errorf("instance name %q must start with lowercase letter or digit", name)
		}
		if !isLower && !isDigit && !isSep {
			return fmt.Errorf("instance name %q may only contain [a-z0-9-_]", name)
		}
	}
	return nil
}

// Exists reports whether the named instance has an instance.json or disk.qcow2.
func (m *Manager) Exists(name string) bool {
	if err := ValidateName(name); err != nil {
		return false
	}
	p := m.Paths(name)
	if _, err := os.Stat(p.ConfigFile); err == nil {
		return true
	}
	if _, err := os.Stat(p.Disk); err == nil {
		return true
	}
	return false
}

// Load reads instance metadata, or synthesizes a legacy config in-memory if disk.qcow2 exists without instance.json.
func (m *Manager) Load(name string) (*InstanceConfig, Paths, error) {
	if err := ValidateName(name); err != nil {
		return nil, Paths{}, err
	}
	p := m.Paths(name)
	data, err := os.ReadFile(p.ConfigFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if _, diskErr := os.Stat(p.Disk); diskErr == nil {
				return m.synthesizeLegacyConfig(name), p, nil
			}
			return nil, p, fmt.Errorf("instance %q does not exist", name)
		}
		return nil, p, err
	}
	var cfg InstanceConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, p, fmt.Errorf("invalid instance config %s: %w", p.ConfigFile, err)
	}
	if cfg.Name == "" {
		cfg.Name = name
	}
	if cfg.CPUs <= 0 {
		cfg.CPUs = m.Config.DefaultCPUs
	}
	if cfg.MemoryMB <= 0 {
		cfg.MemoryMB = m.Config.DefaultMemoryMB
	}
	if cfg.SSHPort <= 0 {
		cfg.SSHPort = BaseSSHPort
	}
	if cfg.User == "" {
		cfg.User = m.Config.DefaultUser
	}
	if cfg.GUIMode == "" {
		cfg.GUIMode = "none"
	}
	if cfg.AudioBackend == "" {
		cfg.AudioBackend = m.Config.DefaultAudioBackend
	}
	return &cfg, p, nil
}

func (m *Manager) synthesizeLegacyConfig(name string) *InstanceConfig {
	sshPort := BaseSSHPort
	if name != config.DefaultInstanceName {
		sshPort = 2223
	}
	user := m.Config.DefaultUser
	if user == "" {
		user = config.CurrentUsername()
	}
	return &InstanceConfig{
		Name:            name,
		BackingImage:    config.ResolveBaseImage(m.Config, m.DataDir),
		CPUs:            2,
		MemoryMB:        2048,
		SSHPort:         sshPort,
		User:            user,
		UID:             os.Getuid(),
		GUIMode:         "none",
		AudioBackend:    m.Config.DefaultAudioBackend,
		AutoPortForward: true,
		Provisioned:     true,
		Legacy:          true,
	}
}

// Save writes instance.json atomically inside the instance directory.
func (m *Manager) Save(cfg *InstanceConfig) error {
	if err := ValidateName(cfg.Name); err != nil {
		return err
	}
	p := m.Paths(cfg.Name)
	if err := os.MkdirAll(p.Dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := p.ConfigFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p.ConfigFile)
}

// List returns all discovered instances sorted by name.
func (m *Manager) List() ([]*InstanceConfig, error) {
	entries, err := os.ReadDir(m.InstancesDir())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []*InstanceConfig
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if !m.Exists(name) {
			continue
		}
		cfg, _, err := m.Load(name)
		if err != nil {
			continue
		}
		out = append(out, cfg)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// AllocateSSHPort finds the lowest unused local SSH port starting at 2222.
func (m *Manager) AllocateSSHPort() (int, error) {
	used := make(map[int]bool)
	instances, err := m.List()
	if err == nil {
		for _, inst := range instances {
			if inst.SSHPort > 0 {
				used[inst.SSHPort] = true
			}
		}
	}
	portCheck := m.PortCheck
	if portCheck == nil {
		portCheck = isTCPPortBound
	}
	for port := BaseSSHPort; port < BaseSSHPort+1000; port++ {
		if used[port] {
			continue
		}
		if portCheck(port) {
			continue
		}
		return port, nil
	}
	return 0, errors.New("no free SSH port found in range 2222-3221")
}

func isTCPPortBound(port int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return true
	}
	_ = ln.Close()
	return false
}

// ReadPID reads an integer PID from path, returning 0 if absent or invalid.
func ReadPID(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

// IsProcessAlive checks whether pid is running on the current OS.
func IsProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

// IsRunning returns true and the PID if the instance's QEMU process is alive.
func (m *Manager) IsRunning(name string) (bool, int) {
	p := m.Paths(name)
	pid := ReadPID(p.PIDFile)
	return IsProcessAlive(pid), pid
}

// IsHostAgentRunning returns true and the PID if the instance's hostagent daemon is alive.
func (m *Manager) IsHostAgentRunning(name string) (bool, int) {
	p := m.Paths(name)
	pid := ReadPID(p.HostAgentPID)
	return IsProcessAlive(pid), pid
}

// CreateOverlayDisk creates a copy-on-write qcow2 overlay backed by backingImage.
func (m *Manager) CreateOverlayDisk(name, backingImage string, sizeGB int) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	if backingImage == "" {
		return errors.New("backing image path cannot be empty")
	}
	if _, err := os.Stat(backingImage); err != nil {
		return fmt.Errorf("backing image %q unavailable: %w", backingImage, err)
	}
	p := m.Paths(name)
	if err := os.MkdirAll(p.Dir, 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(p.Disk); err == nil {
		return fmt.Errorf("disk already exists at %s", p.Disk)
	}

	args := []string{"create", "-f", "qcow2", "-F", "qcow2", "-b", backingImage, p.Disk}
	if sizeGB > 0 {
		args = append(args, fmt.Sprintf("%dG", sizeGB))
	}
	runner := m.RunCmd
	if runner == nil {
		runner = defaultCmdRunner
	}
	out, err := runner("qemu-img", args...)
	if err != nil {
		return fmt.Errorf("qemu-img create failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Delete removes an instance directory. Running VMs require force=true.
func (m *Manager) Delete(name string, force bool) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	p := m.Paths(name)
	if _, err := os.Stat(p.Dir); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("instance %q does not exist", name)
	}
	if running, pid := m.IsRunning(name); running {
		if !force {
			return fmt.Errorf("instance %q is still running (PID %d); stop it first or pass --force", name, pid)
		}
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	if haRunning, haPID := m.IsHostAgentRunning(name); haRunning {
		_ = syscall.Kill(haPID, syscall.SIGKILL)
	}
	return os.RemoveAll(p.Dir)
}
