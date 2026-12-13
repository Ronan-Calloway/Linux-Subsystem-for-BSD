// Package hostagent runs the per-instance background daemon on the Linux host.
package hostagent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/ronancalloway/bsdctl/internal/config"
	"github.com/ronancalloway/bsdctl/internal/fileshare"
	"github.com/ronancalloway/bsdctl/internal/guestagent"
	"github.com/ronancalloway/bsdctl/internal/instance"
	"github.com/ronancalloway/bsdctl/internal/sshutil"
)

// StatusSnapshot is returned over hostagent.sock GET /status and GET /ports.
type StatusSnapshot struct {
	Instance     string                `json:"instance"`
	StartedAt    time.Time             `json:"startedAt"`
	AgentMode    string                `json:"agentMode"` // guest-agent | sockstat-poll | waiting
	Forwards     []ForwardedPort       `json:"forwards"`
	ActiveMounts []string              `json:"activeMounts"`
	LastError    string                `json:"lastError,omitempty"`
	GuestPorts   []guestagent.PortInfo `json:"guestPorts,omitempty"`
}

// ForwardedPort describes an active host->guest SSH local forward.
type ForwardedPort struct {
	HostPort   int                 `json:"hostPort"`
	GuestPort  int                 `json:"guestPort"`
	TargetAddr string              `json:"targetAddr"`
	Info       guestagent.PortInfo `json:"info"`
}

// Agent supervises SSH ControlMaster, real-time port forwarding, auto-mounts, and time sync.
type Agent struct {
	Inst        *instance.InstanceConfig
	Paths       instance.Paths
	GlobalCfg   config.GlobalConfig
	Logger      *log.Logger
	IgnorePorts map[int]bool

	startedAt time.Time
	mu        sync.RWMutex
	agentMode string
	forwards  map[int]ForwardedPort
	mounts    map[string]bool
	guestP    []guestagent.PortInfo
	lastErr   string
}

// New creates a new hostagent instance.
func New(inst *instance.InstanceConfig, paths instance.Paths, globalCfg config.GlobalConfig, logOut io.Writer) *Agent {
	ignored := make(map[int]bool)
	for _, p := range globalCfg.IgnoredForwardPorts {
		ignored[p] = true
	}
	ignored[22] = true
	ignored[47391] = true

	if logOut == nil {
		logOut = os.Stderr
	}
	return &Agent{
		Inst:        inst,
		Paths:       paths,
		GlobalCfg:   globalCfg,
		Logger:      log.New(logOut, fmt.Sprintf("[hostagent:%s] ", inst.Name), log.LstdFlags),
		IgnorePorts: ignored,
		startedAt:   time.Now().UTC(),
		agentMode:   "waiting",
		forwards:    make(map[int]ForwardedPort),
		mounts:      make(map[string]bool),
	}
}

// Run blocks until SIGINT/SIGTERM, HTTP /shutdown, or VM termination.
func (a *Agent) Run(ctx context.Context) error {
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := os.WriteFile(a.Paths.HostAgentPID, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		return err
	}
	defer os.Remove(a.Paths.HostAgentPID)

	_ = os.Remove(a.Paths.HostAgentSock)
	ln, err := net.Listen("unix", a.Paths.HostAgentSock)
	if err != nil {
		return fmt.Errorf("listen %s: %w", a.Paths.HostAgentSock, err)
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(a.Paths.HostAgentSock)
	}()

	srv := &http.Server{Handler: a.httpHandler(cancel)}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.Logger.Printf("http server error: %v", err)
		}
	}()
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutCancel()
		_ = srv.Shutdown(shutCtx)
	}()

	a.Logger.Printf("waiting for SSH on 127.0.0.1:%d...", a.Inst.SSHPort)
	if err := sshutil.WaitReady(ctx, a.Inst, a.Paths, 120*time.Second); err != nil {
		return err
	}

	ctrlCmd, err := sshutil.StartControlMaster(ctx, a.Inst, a.Paths)
	if err != nil {
		a.setError(err.Error())
	} else {
		defer func() {
			if ctrlCmd.Process != nil {
				_ = ctrlCmd.Process.Kill()
				_, _ = ctrlCmd.Process.Wait()
			}
		}()
	}

	// Start auto port-forwarding supervisor.
	if a.Inst.AutoPortForward {
		go a.runPortForwardLoop(ctx)
	}

	// Start auto-mount supervisors.
	for _, m := range a.Inst.Mounts {
		if m.AutoMount {
			go a.runMountLoop(ctx, m)
		}
	}

	// Watch host sleep/resume clock jumps to resync guest clock.
	go a.runTimeSyncLoop(ctx)

	// Dynamically reclaim unused guest memory via QEMU VirtIO balloon.
	go a.runBalloonLoop(ctx)

	// Watch QEMU process so hostagent exits cleanly if VM powers off.
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			a.cleanupForwards()
			return nil
		case <-ticker.C:
			pid := instance.ReadPID(a.Paths.PIDFile)
			if pid != 0 && !instance.IsProcessAlive(pid) {
				a.Logger.Printf("QEMU exited; shutting down hostagent")
				a.cleanupForwards()
				return nil
			}
		}
	}
}

func (a *Agent) httpHandler(cancel context.CancelFunc) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(a.Snapshot())
	})
	mux.HandleFunc("/ports", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(a.Snapshot().Forwards)
	})
	mux.HandleFunc("/shutdown", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("shutting down\n"))
		go cancel()
	})
	return mux
}

// Snapshot returns a thread-safe copy of hostagent status.
func (a *Agent) Snapshot() StatusSnapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()

	fwds := make([]ForwardedPort, 0, len(a.forwards))
	for _, f := range a.forwards {
		fwds = append(fwds, f)
	}
	mounts := make([]string, 0, len(a.mounts))
	for m, ok := range a.mounts {
		if ok {
			mounts = append(mounts, m)
		}
	}
	return StatusSnapshot{
		Instance:     a.Inst.Name,
		StartedAt:    a.startedAt,
		AgentMode:    a.agentMode,
		Forwards:     fwds,
		ActiveMounts: mounts,
		LastError:    a.lastErr,
		GuestPorts:   append([]guestagent.PortInfo(nil), a.guestP...),
	}
}

func (a *Agent) setMode(mode string) {
	a.mu.Lock()
	a.agentMode = mode
	a.mu.Unlock()
}

func (a *Agent) setError(msg string) {
	a.mu.Lock()
	a.lastErr = msg
	a.mu.Unlock()
}

func (a *Agent) runMountLoop(ctx context.Context, m config.MountSpec) {
	for {
		if ctx.Err() != nil {
			return
		}
		a.mu.Lock()
		a.mounts[m.GuestPath] = true
		a.mu.Unlock()

		var err error
		switch m.Mode {
		case "nfs":
			err = fileshare.MountNFS(ctx, a.Inst, a.Paths, fileshare.DefaultSLIRPHostIP, m.HostPath, m.GuestPath, m.ReadOnly)
			if err == nil {
				// NFS stays mounted inside kernel; sleep until cancelled.
				<-ctx.Done()
				return
			}
		default:
			err = fileshare.MountReverseSSHFS(ctx, a.Inst, a.Paths, m)
		}

		a.mu.Lock()
		delete(a.mounts, m.GuestPath)
		a.mu.Unlock()

		if err != nil && ctx.Err() == nil {
			a.Logger.Printf("mount %s -> %s exited (%v); retrying in 5s", m.HostPath, m.GuestPath, err)
			a.setError(err.Error())
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (a *Agent) runTimeSyncLoop(ctx context.Context) {
	prev := time.Now()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			monoDelta := now.Sub(prev)
			wallDelta := now.Round(0).Sub(prev.Round(0))
			jump := wallDelta - monoDelta
			if jump < 0 {
				jump = -jump
			}
			prev = now
			if jump > 15*time.Second {
				a.Logger.Printf("detected host clock jump (%s); syncing guest clock", jump)
				cmd := fmt.Sprintf("doas date -u %s >/dev/null 2>&1 || true", now.UTC().Format("200601021504.05"))
				_, _ = sshutil.Output(ctx, a.Inst, a.Paths, cmd)
			}
		}
	}
}

// QuerySocketStatus fetches StatusSnapshot from a running hostagent UNIX socket.
func QuerySocketStatus(sockPath string) (*StatusSnapshot, error) {
	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return net.DialTimeout("unix", sockPath, 2*time.Second)
			},
		},
	}
	resp, err := client.Get("http://hostagent/status")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var snap StatusSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

// SpawnDetached starts `bsdctl hostagent <name>` in the background if not already running.
func SpawnDetached(mgr *instance.Manager, name string) error {
	if running, _ := mgr.IsHostAgentRunning(name); running {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	paths := mgr.Paths(name)
	if err := os.MkdirAll(paths.Dir, 0o755); err != nil {
		return err
	}
	logFile, err := os.OpenFile(paths.HostAgentLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer logFile.Close()

	cmd := exec.Command(exe, "hostagent", name)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// StopSocket sends HTTP POST /shutdown to hostagent.sock and waits briefly for PID exit.
func StopSocket(paths instance.Paths) {
	pid := instance.ReadPID(paths.HostAgentPID)
	if !instance.IsProcessAlive(pid) {
		_ = os.Remove(paths.HostAgentPID)
		_ = os.Remove(paths.HostAgentSock)
		return
	}
	if _, err := os.Stat(paths.HostAgentSock); err == nil {
		client := &http.Client{
			Timeout: 2 * time.Second,
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return net.DialTimeout("unix", paths.HostAgentSock, 1*time.Second)
				},
			},
		}
		resp, err := client.Post("http://hostagent/shutdown", "text/plain", nil)
		if err == nil {
			_ = resp.Body.Close()
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !instance.IsProcessAlive(pid) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if instance.IsProcessAlive(pid) {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	_ = os.Remove(paths.HostAgentPID)
	_ = os.Remove(paths.HostAgentSock)
}

// readStreamLines reads newline-delimited guestagent.Event lines safely.
func readStreamLines(r io.Reader, onEvent func(guestagent.Event)) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		var ev guestagent.Event
		if err := json.Unmarshal(scanner.Bytes(), &ev); err != nil {
			continue
		}
		onEvent(ev)
	}
	return scanner.Err()
}
