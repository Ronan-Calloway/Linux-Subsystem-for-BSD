// Package config manages global bsdctl configuration and path resolution.
package config

import (
	"encoding/json"
	"errors"
	"os"
	"os/user"
	"path/filepath"
)

const (
	DefaultBaseImageName = "FreeBSD-14.4-RELEASE-amd64.qcow2"
	DefaultInstanceName  = "default"
)

// MountSpec describes a host directory mount or sync target inside the FreeBSD guest.
type MountSpec struct {
	Name      string `json:"name,omitempty"`
	HostPath  string `json:"hostPath"`
	GuestPath string `json:"guestPath"`
	Mode      string `json:"mode"` // sshfs | nfs | sync
	ReadOnly  bool   `json:"readOnly,omitempty"`
	AutoMount bool   `json:"autoMount,omitempty"`
}

// GlobalConfig stores user-wide bsdctl defaults in ~/.config/bsdctl/config.json.
type GlobalConfig struct {
	DefaultInstance     string      `json:"defaultInstance"`
	DataDir             string      `json:"dataDir,omitempty"`
	BaseImage           string      `json:"baseImage,omitempty"`
	DefaultCPUs         int         `json:"defaultCPUs"`
	DefaultMemoryMB     int         `json:"defaultMemoryMB"`
	DefaultUser         string      `json:"defaultUser"`
	DefaultGUIBackend   string      `json:"defaultGUIBackend"`   // spice | gtk | vnc | none
	DefaultAudioBackend string      `json:"defaultAudioBackend"` // pa | pipewire | none
	DefaultMounts       []MountSpec `json:"defaultMounts,omitempty"`
	IgnoredForwardPorts []int       `json:"ignoredForwardPorts,omitempty"`
	IdleTimeoutSeconds  int         `json:"idleTimeoutSeconds,omitempty"`
	ShellLoginPrompt    bool        `json:"shellLoginPrompt,omitempty"`
}

// DefaultGlobalConfig returns sensible defaults mirroring WSL 2 behavior.
func DefaultGlobalConfig() GlobalConfig {
	username := CurrentUsername()
	return GlobalConfig{
		DefaultInstance:     DefaultInstanceName,
		DefaultCPUs:         2,
		DefaultMemoryMB:     2048,
		DefaultUser:         username,
		DefaultGUIBackend:   "spice",
		DefaultAudioBackend: "pa",
		IgnoredForwardPorts: []int{22, 47391},
		IdleTimeoutSeconds:  0,
	}
}

// CurrentUsername returns the effective host user name.
func CurrentUsername() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	if cur, err := user.Current(); err == nil && cur.Username != "" {
		return cur.Username
	}
	return "freebsd"
}

// GlobalConfigPath returns ~/.config/bsdctl/config.json.
func GlobalConfigPath() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "bsdctl", "config.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "bsdctl", "config.json"), nil
}

// LoadGlobal loads the global configuration from the standard user config path.
func LoadGlobal() (GlobalConfig, error) {
	path, err := GlobalConfigPath()
	if err != nil {
		return DefaultGlobalConfig(), err
	}
	return LoadGlobalFrom(path)
}

// LoadGlobalFrom loads GlobalConfig from a specific JSON path, filling missing defaults.
func LoadGlobalFrom(path string) (GlobalConfig, error) {
	cfg := DefaultGlobalConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}
	applyDefaults(&cfg)
	return cfg, nil
}

func applyDefaults(cfg *GlobalConfig) {
	def := DefaultGlobalConfig()
	if cfg.DefaultInstance == "" {
		cfg.DefaultInstance = def.DefaultInstance
	}
	if cfg.DefaultCPUs <= 0 {
		cfg.DefaultCPUs = def.DefaultCPUs
	}
	if cfg.DefaultMemoryMB <= 0 {
		cfg.DefaultMemoryMB = def.DefaultMemoryMB
	}
	if cfg.DefaultUser == "" {
		cfg.DefaultUser = def.DefaultUser
	}
	if cfg.DefaultGUIBackend == "" {
		cfg.DefaultGUIBackend = def.DefaultGUIBackend
	}
	if cfg.DefaultAudioBackend == "" {
		cfg.DefaultAudioBackend = def.DefaultAudioBackend
	}
	if len(cfg.IgnoredForwardPorts) == 0 {
		cfg.IgnoredForwardPorts = def.IgnoredForwardPorts
	}
}

// SaveGlobal persists GlobalConfig to the standard user config path.
func SaveGlobal(cfg GlobalConfig) error {
	path, err := GlobalConfigPath()
	if err != nil {
		return err
	}
	return SaveGlobalTo(path, cfg)
}

// SaveGlobalTo writes GlobalConfig atomically to path.
func SaveGlobalTo(path string, cfg GlobalConfig) error {
	applyDefaults(&cfg)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ResolveDataDir determines the root directory holding images/ and instances/.
func ResolveDataDir(cfg GlobalConfig) string {
	if env := os.Getenv("BSDCTL_HOME"); env != "" {
		return filepath.Clean(env)
	}
	if cfg.DataDir != "" {
		return filepath.Clean(cfg.DataDir)
	}

	var starts []string
	if cwd, err := os.Getwd(); err == nil {
		starts = append(starts, cwd)
	}
	if exe, err := os.Executable(); err == nil {
		starts = append(starts, filepath.Dir(exe))
	}

	for _, start := range starts {
		if found := walkUpForWorkspace(start); found != "" {
			return found
		}
	}

	if xdgData := os.Getenv("XDG_DATA_HOME"); xdgData != "" {
		return filepath.Join(xdgData, "bsdctl")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".local", "share", "bsdctl")
	}
	return filepath.Join(".", ".bsdctl")
}

func walkUpForWorkspace(start string) string {
	dir := filepath.Clean(start)
	for {
		baseImg := filepath.Join(dir, "images", DefaultBaseImageName)
		if info, err := os.Stat(baseImg); err == nil && !info.IsDir() {
			return dir
		}
		instDir := filepath.Join(dir, "instances")
		if info, err := os.Stat(instDir); err == nil && info.IsDir() {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// ResolveBaseImage returns the configured backing qcow2 image path.
func ResolveBaseImage(cfg GlobalConfig, dataDir string) string {
	if cfg.BaseImage != "" {
		return filepath.Clean(cfg.BaseImage)
	}
	return filepath.Join(dataDir, "images", DefaultBaseImageName)
}

// ResolveGuestAgentBinary locates the cross-compiled FreeBSD bsd-guest-agent binary.
func ResolveGuestAgentBinary() string {
	var candidates []string
	if env := os.Getenv("BSD_GUEST_AGENT_BIN"); env != "" {
		candidates = append(candidates, env)
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, "bsd-guest-agent"),
			filepath.Join(exeDir, "..", "bin", "bsd-guest-agent"),
			filepath.Join(exeDir, "..", "share", "bsdctl", "bsd-guest-agent"),
		)
	}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(cwd, "bin", "bsd-guest-agent"),
			filepath.Join(cwd, "bsdctl", "bin", "bsd-guest-agent"),
		)
	}
	if xdgData := os.Getenv("XDG_DATA_HOME"); xdgData != "" {
		candidates = append(candidates, filepath.Join(xdgData, "bsdctl", "bsd-guest-agent"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".local", "share", "bsdctl", "bsd-guest-agent"))
	}

	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return filepath.Clean(c)
		}
	}
	return ""
}
