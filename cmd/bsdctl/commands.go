package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"text/tabwriter"
	"time"

	"github.com/ronancalloway/bsdctl/internal/config"
	"github.com/ronancalloway/bsdctl/internal/dotfiles"
	"github.com/ronancalloway/bsdctl/internal/fileshare"
	"github.com/ronancalloway/bsdctl/internal/gui"
	"github.com/ronancalloway/bsdctl/internal/hostagent"
	"github.com/ronancalloway/bsdctl/internal/instance"
	"github.com/ronancalloway/bsdctl/internal/provision"
	"github.com/ronancalloway/bsdctl/internal/qemu"
	"github.com/ronancalloway/bsdctl/internal/sshutil"
)

func (a *appContext) cmdCreate(args []string) error {
	fs := flag.NewFlagSet("create", flag.ContinueOnError)
	cpus := fs.Int("cpus", a.cfg.DefaultCPUs, "CPU cores")
	mem := fs.Int("memory", a.cfg.DefaultMemoryMB, "Memory in MiB")
	diskGB := fs.Int("disk-size", 0, "Optional virtual disk size in GB")
	fromInst := fs.String("from", "", "Optional existing instance to clone/overlay from")
	guiMode := fs.String("gui", "none", "Display mode: none|spice|gtk|vnc")
	user := fs.String("user", a.cfg.DefaultUser, "Guest username")
	cidata := fs.Bool("provision-cidata", false, "Generate nuageinit cidata.iso")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: bsdctl create <name> [flags]")
	}
	name := fs.Arg(0)
	if err := instance.ValidateName(name); err != nil {
		return err
	}
	if a.mgr.Exists(name) {
		return fmt.Errorf("instance %q already exists", name)
	}

	backing := config.ResolveBaseImage(a.cfg, a.dataDir)
	provisioned := false
	if *fromInst != "" {
		if running, _ := a.mgr.IsRunning(*fromInst); running {
			return fmt.Errorf("source instance %q is running; stop it before creating a derivative overlay", *fromInst)
		}
		_, srcPaths, err := a.mgr.Load(*fromInst)
		if err != nil {
			return err
		}
		backing = srcPaths.Disk
		provisioned = true
	}

	port, err := a.mgr.AllocateSSHPort()
	if err != nil {
		return err
	}
	if err := a.mgr.CreateOverlayDisk(name, backing, *diskGB); err != nil {
		return err
	}

	inst := &instance.InstanceConfig{
		Name:            name,
		CreatedAt:       time.Now().UTC(),
		BackingImage:    backing,
		CPUs:            *cpus,
		MemoryMB:        *mem,
		SSHPort:         port,
		User:            *user,
		UID:             os.Getuid(),
		GUIMode:         *guiMode,
		AudioBackend:    a.cfg.DefaultAudioBackend,
		Mounts:          append([]config.MountSpec(nil), a.cfg.DefaultMounts...),
		AutoPortForward: true,
		Provisioned:     provisioned,
	}

	if *cidata {
		paths := a.mgr.Paths(name)
		keys, _ := provision.DiscoverHostSSHPubKeys()
		if _, err := provision.GenerateCIDataISO(paths.CIDataISO, inst.User, inst.UID, inst.Name, keys, nil); err != nil {
			return err
		}
	}

	if err := a.mgr.Save(inst); err != nil {
		return err
	}
	fmt.Printf("Created instance %q (SSH 127.0.0.1:%d, backing=%s)\n", name, port, backing)
	return nil
}

func (a *appContext) cmdStart(args []string) error {
	fs := flag.NewFlagSet("start", flag.ContinueOnError)
	guiFlag := fs.String("gui", "", "Override GUI mode: none|spice|gtk|vnc")
	noAgent := fs.Bool("no-agent", false, "Do not start hostagent daemon")
	waitSSH := fs.Bool("wait", true, "Wait until SSH is ready")
	if err := fs.Parse(args); err != nil {
		return err
	}
	name := a.cfg.DefaultInstance
	if fs.NArg() > 0 {
		name = fs.Arg(0)
	}
	return a.startInstance(name, *guiFlag, !*noAgent, *waitSSH)
}

func (a *appContext) startInstance(name, guiOverride string, withAgent, waitSSH bool) error {
	inst, paths, err := a.mgr.Load(name)
	if err != nil {
		return err
	}
	if guiOverride != "" {
		inst.GUIMode = guiOverride
		if !inst.Legacy {
			_ = a.mgr.Save(inst)
		}
	}

	running, pid := a.mgr.IsRunning(name)
	if !running {
		_, hasCIData := os.Stat(paths.CIDataISO)
		opts := qemu.StartOptions{
			GUIMode:      inst.GUIMode,
			AudioBackend: inst.AudioBackend,
			AttachCIData: !inst.Provisioned && hasCIData == nil,
			Daemon:       true,
		}
		if err := qemu.Start(inst, paths, opts); err != nil {
			return err
		}
		pid = instance.ReadPID(paths.PIDFile)
		fmt.Printf("Started %q (PID %d, SSH 127.0.0.1:%d, gui=%s)\n", name, pid, inst.SSHPort, inst.GUIMode)
	} else {
		fmt.Printf("Instance %q is already running (PID %d, SSH 127.0.0.1:%d)\n", name, pid, inst.SSHPort)
	}

	if withAgent && (inst.AutoPortForward || len(inst.Mounts) > 0) {
		if err := hostagent.SpawnDetached(a.mgr, name); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not start hostagent: %v\n", err)
		}
	}

	if waitSSH {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		if err := sshutil.WaitReady(ctx, inst, paths, 90*time.Second); err != nil {
			return err
		}
	}
	return nil
}

func (a *appContext) ensureRunningAndReady(name string) (*instance.InstanceConfig, instance.Paths, error) {
	inst, paths, err := a.mgr.Load(name)
	if err != nil {
		return nil, paths, err
	}
	if running, _ := a.mgr.IsRunning(name); !running {
		if err := a.startInstance(name, "", true, true); err != nil {
			return nil, paths, err
		}
		return a.mgr.Load(name)
	}
	if inst.AutoPortForward {
		if haRunning, _ := a.mgr.IsHostAgentRunning(name); !haRunning {
			_ = hostagent.SpawnDetached(a.mgr, name)
		}
	}
	return inst, paths, nil
}

func (a *appContext) cmdStop(args []string) error {
	fs := flag.NewFlagSet("stop", flag.ContinueOnError)
	timeout := fs.Int("timeout", 20, "Graceful shutdown timeout in seconds")
	if err := fs.Parse(args); err != nil {
		return err
	}
	name := a.cfg.DefaultInstance
	if fs.NArg() > 0 {
		name = fs.Arg(0)
	}
	_, paths, err := a.mgr.Load(name)
	if err != nil {
		return err
	}
	hostagent.StopSocket(paths)
	if err := qemu.GracefulShutdown(paths, time.Duration(*timeout)*time.Second); err != nil {
		return err
	}
	fmt.Printf("Stopped %q\n", name)
	return nil
}

func (a *appContext) cmdTerminate(args []string) error {
	name := a.cfg.DefaultInstance
	if len(args) > 0 {
		name = args[0]
	}
	_, paths, err := a.mgr.Load(name)
	if err != nil {
		return err
	}
	hostagent.StopSocket(paths)
	if err := qemu.ForceKill(paths); err != nil {
		return err
	}
	fmt.Printf("Terminated %q\n", name)
	return nil
}

func (a *appContext) cmdList() error {
	items, err := a.mgr.List()
	if err != nil {
		return err
	}
	if len(items) == 0 {
		fmt.Println("No instances found. Run 'bsdctl create <name>' to create one.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tSTATE\tSSH\tGUI\tCPUS\tMEM(MiB)\tHOSTAGENT")
	for _, inst := range items {
		state := "Stopped"
		if running, pid := a.mgr.IsRunning(inst.Name); running {
			state = fmt.Sprintf("Running (%d)", pid)
		}
		haState := "Stopped"
		if ha, pid := a.mgr.IsHostAgentRunning(inst.Name); ha {
			haState = fmt.Sprintf("Running (%d)", pid)
		}
		defMark := ""
		if inst.Name == a.cfg.DefaultInstance {
			defMark = "*"
		}
		fmt.Fprintf(w, "%s%s\t%s\t127.0.0.1:%d\t%s\t%d\t%d\t%s\n",
			inst.Name, defMark, state, inst.SSHPort, inst.GUIMode, inst.CPUs, inst.MemoryMB, haState)
	}
	return w.Flush()
}

func (a *appContext) cmdStatus(args []string) error {
	name := a.cfg.DefaultInstance
	if len(args) > 0 {
		name = args[0]
	}
	inst, paths, err := a.mgr.Load(name)
	if err != nil {
		return err
	}
	running, pid := a.mgr.IsRunning(name)
	haRunning, haPID := a.mgr.IsHostAgentRunning(name)

	fmt.Printf("Instance:  %s\n", inst.Name)
	fmt.Printf("Disk:      %s\n", paths.Disk)
	fmt.Printf("Backing:   %s\n", inst.BackingImage)
	fmt.Printf("Resources: %d vCPU, %d MiB RAM\n", inst.CPUs, inst.MemoryMB)
	fmt.Printf("SSH:       %s@127.0.0.1:%d\n", inst.User, inst.SSHPort)
	fmt.Printf("GUI Mode:  %s (audio=%s)\n", inst.GUIMode, inst.AudioBackend)
	if running {
		fmt.Printf("VM State:  Running (PID %d)\n", pid)
	} else {
		fmt.Printf("VM State:  Stopped\n")
	}
	if haRunning {
		fmt.Printf("HostAgent: Running (PID %d)\n", haPID)
		if snap, err := hostagent.QuerySocketStatus(paths.HostAgentSock); err == nil {
			fmt.Printf("AgentMode: %s\n", snap.AgentMode)
			fmt.Printf("Forwards:  %d active\n", len(snap.Forwards))
			for _, f := range snap.Forwards {
				fmt.Printf("  - 127.0.0.1:%d -> guest %s:%d (%s)\n", f.HostPort, f.TargetAddr, f.GuestPort, f.Info.Process)
			}
			if snap.LastError != "" {
				fmt.Printf("LastError: %s\n", snap.LastError)
			}
		}
	} else {
		fmt.Printf("HostAgent: Stopped\n")
	}
	return nil
}

func (a *appContext) cmdShell(name string) error {
	inst, paths, err := a.ensureRunningAndReady(name)
	if err != nil {
		return err
	}
	guestCWD := resolveGuestCWD(inst)
	return sshutil.Shell(inst, paths, guestCWD, a.cfg.ShellLoginPrompt)
}

func (a *appContext) cmdExecSubcommand(defaultDistro string, args []string) (int, error) {
	beforeDash, afterDash, hasDash := splitDash(args)
	fs := flag.NewFlagSet("exec", flag.ContinueOnError)
	syncFlag := fs.Bool("sync", false, "Sync CWD to guest before execution and pull changes back")
	ttyFlag := fs.Bool("tty", false, "Force TTY allocation")
	if err := fs.Parse(beforeDash); err != nil {
		return 1, err
	}

	name := defaultDistro
	cmdArgs := afterDash
	rest := fs.Args()
	if hasDash {
		if len(rest) > 0 {
			name = rest[0]
		}
	} else {
		if len(rest) > 0 && a.mgr.Exists(rest[0]) {
			name = rest[0]
			cmdArgs = rest[1:]
		} else {
			cmdArgs = rest
		}
	}
	return a.cmdExec(name, cmdArgs, *syncFlag, *ttyFlag)
}

func (a *appContext) cmdExec(name string, cmdArgs []string, syncCWD, forceTTY bool) (int, error) {
	if len(cmdArgs) == 0 {
		return 1, errors.New("usage: bsdctl exec [name] [--sync] -- <cmd...>")
	}
	inst, paths, err := a.ensureRunningAndReady(name)
	if err != nil {
		return 1, err
	}

	guestCWD := resolveGuestCWD(inst)
	hostCWD, cwdErr := os.Getwd()
	if syncCWD && cwdErr == nil {
		if guestCWD == "" {
			guestCWD = filepath.ToSlash(filepath.Join("/tmp/bsdctl-sync", filepath.Base(hostCWD)))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := fileshare.SyncDirToGuest(ctx, inst, paths, hostCWD, guestCWD, []string{".git"}); err != nil {
			return 1, err
		}
		code, execErr := sshutil.Exec(inst, paths, guestCWD, cmdArgs, forceTTY)
		_ = fileshare.SyncDirFromGuest(ctx, inst, paths, guestCWD, hostCWD, []string{".git"})
		return code, execErr
	}

	return sshutil.Exec(inst, paths, guestCWD, cmdArgs, forceTTY)
}

func resolveGuestCWD(inst *instance.InstanceConfig) string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	if mapped, ok := fileshare.MapHostToGuest(cwd, inst.Mounts); ok {
		return mapped
	}
	return ""
}

func (a *appContext) cmdDelete(args []string) error {
	fs := flag.NewFlagSet("delete", flag.ContinueOnError)
	force := fs.Bool("force", false, "Force kill if running")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: bsdctl delete <name> [--force]")
	}
	name := fs.Arg(0)
	if err := a.mgr.Delete(name, *force); err != nil {
		return err
	}
	fmt.Printf("Deleted %q\n", name)
	return nil
}

func (a *appContext) cmdSetDefault(args []string) error {
	if len(args) < 1 {
		return errors.New("usage: bsdctl set-default <name>")
	}
	name := args[0]
	if !a.mgr.Exists(name) {
		return fmt.Errorf("instance %q does not exist", name)
	}
	a.cfg.DefaultInstance = name
	if err := config.SaveGlobal(a.cfg); err != nil {
		return err
	}
	fmt.Printf("Default instance set to %q\n", name)
	return nil
}

func (a *appContext) cmdProvision(args []string) error {
	fs := flag.NewFlagSet("provision", flag.ContinueOnError)
	mode := fs.String("mode", "ssh", "Provision mode: ssh|serial|cidata")
	deployAgent := fs.Bool("deploy-agent", true, "Upload and enable bsd-guest-agent rc.d service")
	if err := fs.Parse(args); err != nil {
		return err
	}
	name := a.cfg.DefaultInstance
	if fs.NArg() > 0 {
		name = fs.Arg(0)
	}
	inst, paths, err := a.mgr.Load(name)
	if err != nil {
		return err
	}
	keys, _ := provision.DiscoverHostSSHPubKeys()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	switch *mode {
	case "cidata":
		iso, err := provision.GenerateCIDataISO(paths.CIDataISO, inst.User, inst.UID, inst.Name, keys, nil)
		if err != nil {
			return err
		}
		fmt.Printf("Generated %s\n", iso)
		return nil
	case "serial":
		if err := provision.SerialBootstrap(ctx, paths.SerialSock, inst.User, inst.UID, inst.Name, keys); err != nil {
			return err
		}
	case "ssh":
		if err := provision.ProvisionOverSSH(ctx, inst, paths, keys); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported provision mode %q", *mode)
	}

	if *deployAgent {
		agentBin := config.ResolveGuestAgentBinary()
		if agentBin == "" {
			return errors.New("bsd-guest-agent binary not found; build with 'make build-guest'")
		}
		if err := provision.DeployGuestAgent(ctx, inst, paths, agentBin); err != nil {
			return err
		}
		fmt.Printf("Deployed and started bsd-guest-agent on %q\n", name)
	}
	if !inst.Legacy {
		inst.Provisioned = true
		_ = a.mgr.Save(inst)
	}
	fmt.Printf("Provisioned %q successfully\n", name)
	return nil
}

func (a *appContext) cmdMount(defaultDistro string, args []string) error {
	fs := flag.NewFlagSet("mount", flag.ContinueOnError)
	mode := fs.String("mode", "sshfs", "Mount mode: sshfs|nfs")
	ro := fs.Bool("ro", false, "Read-only mount")
	persist := fs.Bool("persist", false, "Save mount into instance.json for auto-mount")
	if err := fs.Parse(args); err != nil {
		return err
	}

	name := defaultDistro
	var hostDir, guestDir string
	switch fs.NArg() {
	case 2:
		hostDir, guestDir = fs.Arg(0), fs.Arg(1)
	case 3:
		name, hostDir, guestDir = fs.Arg(0), fs.Arg(1), fs.Arg(2)
	default:
		return errors.New("usage: bsdctl mount [name] <hostDir> <guestDir> [--mode sshfs|nfs] [--ro] [--persist]")
	}

	absHost, err := filepath.Abs(hostDir)
	if err != nil {
		return err
	}
	inst, paths, err := a.ensureRunningAndReady(name)
	if err != nil {
		return err
	}

	spec := config.MountSpec{
		HostPath:  absHost,
		GuestPath: guestDir,
		Mode:      *mode,
		ReadOnly:  *ro,
		AutoMount: *persist,
	}

	if *persist && !inst.Legacy {
		inst.Mounts = append(inst.Mounts, spec)
		if err := a.mgr.Save(inst); err != nil {
			return err
		}
	}

	ctx := context.Background()
	if *mode == "nfs" {
		if err := fileshare.MountNFS(ctx, inst, paths, fileshare.DefaultSLIRPHostIP, absHost, guestDir, *ro); err != nil {
			return err
		}
		fmt.Printf("Mounted %s -> %s:%s (NFS)\n", absHost, name, guestDir)
		return nil
	}

	fmt.Printf("Streaming reverse-SSHFS %s -> %s:%s (Ctrl+C to unmount)...\n", absHost, name, guestDir)
	return fileshare.MountReverseSSHFS(ctx, inst, paths, spec)
}

func (a *appContext) cmdUmount(defaultDistro string, args []string) error {
	name := defaultDistro
	var guestDir string
	switch len(args) {
	case 1:
		guestDir = args[0]
	case 2:
		name, guestDir = args[0], args[1]
	default:
		return errors.New("usage: bsdctl umount [name] <guestDir>")
	}
	inst, paths, err := a.mgr.Load(name)
	if err != nil {
		return err
	}
	return fileshare.UnmountGuest(context.Background(), inst, paths, guestDir)
}

func (a *appContext) cmdSync(defaultDistro string, args []string) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	pull := fs.Bool("pull", false, "Pull changes from guest back to host")
	if err := fs.Parse(args); err != nil {
		return err
	}
	name := defaultDistro
	hostDir, err := os.Getwd()
	if err != nil {
		return err
	}
	guestDir := ""

	switch fs.NArg() {
	case 0:
	case 1:
		if a.mgr.Exists(fs.Arg(0)) {
			name = fs.Arg(0)
		} else {
			hostDir = fs.Arg(0)
		}
	case 2:
		if a.mgr.Exists(fs.Arg(0)) {
			name = fs.Arg(0)
			hostDir = fs.Arg(1)
		} else {
			hostDir = fs.Arg(0)
			guestDir = fs.Arg(1)
		}
	default:
		name, hostDir, guestDir = fs.Arg(0), fs.Arg(1), fs.Arg(2)
	}

	absHost, err := filepath.Abs(hostDir)
	if err != nil {
		return err
	}
	inst, paths, err := a.ensureRunningAndReady(name)
	if err != nil {
		return err
	}
	if guestDir == "" {
		if mapped, ok := fileshare.MapHostToGuest(absHost, inst.Mounts); ok {
			guestDir = mapped
		} else {
			guestDir = filepath.ToSlash(filepath.Join("/tmp/bsdctl-sync", filepath.Base(absHost)))
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if *pull {
		if err := fileshare.SyncDirFromGuest(ctx, inst, paths, guestDir, absHost, []string{".git"}); err != nil {
			return err
		}
		fmt.Printf("Synced %s:%s -> %s\n", name, guestDir, absHost)
		return nil
	}
	if err := fileshare.SyncDirToGuest(ctx, inst, paths, absHost, guestDir, []string{".git"}); err != nil {
		return err
	}
	fmt.Printf("Synced %s -> %s:%s\n", absHost, name, guestDir)
	return nil
}

func (a *appContext) cmdPorts(defaultDistro string, args []string) error {
	name := defaultDistro
	if len(args) > 0 {
		name = args[0]
	}
	_, paths, err := a.mgr.Load(name)
	if err != nil {
		return err
	}
	snap, err := hostagent.QuerySocketStatus(paths.HostAgentSock)
	if err != nil {
		return fmt.Errorf("hostagent unavailable for %q: %w", name, err)
	}
	if len(snap.Forwards) == 0 {
		fmt.Printf("No active forwarded ports for %q (agent mode: %s).\n", name, snap.AgentMode)
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "HOST\tGUEST\tPROTO\tPROCESS\tPID")
	for _, f := range snap.Forwards {
		fmt.Fprintf(w, "127.0.0.1:%d\t%s:%d\t%s\t%s\t%d\n",
			f.HostPort, f.TargetAddr, f.GuestPort, f.Info.Proto, f.Info.Process, f.Info.PID)
	}
	return w.Flush()
}

func (a *appContext) cmdDesktop(defaultDistro string, args []string) error {
	fs := flag.NewFlagSet("desktop", flag.ContinueOnError)
	startX := fs.Bool("start-x", true, "Ensure Xorg/i3 is started on :0 inside guest")
	if err := fs.Parse(args); err != nil {
		return err
	}
	name := defaultDistro
	if fs.NArg() > 0 {
		name = fs.Arg(0)
	}
	inst, paths, err := a.mgr.Load(name)
	if err != nil {
		return err
	}
	if running, _ := a.mgr.IsRunning(name); !running {
		guiMode := inst.GUIMode
		if guiMode == "" || guiMode == "none" {
			guiMode = a.cfg.DefaultGUIBackend
			if guiMode == "" || guiMode == "none" {
				guiMode = "spice"
			}
		}
		if err := a.startInstance(name, guiMode, true, true); err != nil {
			return err
		}
		inst, paths, err = a.mgr.Load(name)
		if err != nil {
			return err
		}
		inst.GUIMode = guiMode
	} else if inst.GUIMode == "" || inst.GUIMode == "none" {
		if _, statErr := os.Stat(paths.SpiceSock); statErr == nil {
			inst.GUIMode = "spice"
		}
	}
	return gui.LaunchDesktop(context.Background(), inst, paths, *startX)
}

func (a *appContext) cmdSession(defaultDistro string, args []string) error {
	fs := flag.NewFlagSet("session", flag.ContinueOnError)
	mode := fs.String("mode", "auto", "Session display mode: auto|xwayland|x11")
	windowed := fs.Bool("windowed", false, "Run Xwayland in a window instead of fullscreen")
	noGrab := fs.Bool("no-grab", false, "Do not grab host keyboard shortcuts in Xwayland")
	installDM := fs.Bool("install-dm", false, "Install Display Manager xsession entry into /usr/share/xsessions")
	if err := fs.Parse(args); err != nil {
		return err
	}
	name := defaultDistro
	if fs.NArg() > 0 {
		name = fs.Arg(0)
	}

	if *installDM {
		exe, err := os.Executable()
		if err != nil {
			exe = filepath.Join(os.Getenv("HOME"), ".local", "bin", "bsdctl")
		}
		content := gui.RenderXSessionDesktop(exe, name)
		tmp, err := os.CreateTemp("", "freebsd-i3-*.desktop")
		if err != nil {
			return err
		}
		tmpPath := tmp.Name()
		if _, err := tmp.WriteString(content); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return err
		}
		_ = tmp.Close()
		defer os.Remove(tmpPath)

		target := fmt.Sprintf("/usr/share/xsessions/freebsd-i3-%s.desktop", name)
		if name == "default" {
			target = "/usr/share/xsessions/freebsd-i3.desktop"
		}
		cmd := exec.Command("sudo", "install", "-m", "0644", tmpPath, target)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("install %s: %w", target, err)
		}
		fmt.Printf("Installed Display Manager session at %s\n", target)
		return nil
	}

	var splashStop func()
	if (*mode == "x11" || (*mode == "auto" && os.Getenv("WAYLAND_DISPLAY") == "")) && os.Getenv("DISPLAY") != "" {
		_ = exec.Command("xsetroot", "-solid", "#181825", "-cursor_name", "left_ptr").Run()
		wp := filepath.Join(a.dataDir, "dotfiles-bsd", "wallpapers", "mocha.png")
		if _, statErr := os.Stat(wp); statErr == nil {
			_ = exec.Command("feh", "--bg-fill", wp).Run()
		}
		if running, _ := a.mgr.IsRunning(name); !running {
			splashStop = startX11BootSplash(name)
		}
	}

	inst, paths, err := a.ensureRunningAndReady(name)
	if splashStop != nil {
		splashStop()
	}
	if err != nil {
		return err
	}
	opts := gui.DefaultSessionOptions()
	opts.Mode = *mode
	opts.Fullscreen = !*windowed
	opts.HostGrab = !*noGrab
	return gui.LaunchSession(context.Background(), inst, paths, opts)
}

func startX11BootSplash(name string) func() {
	zenityBin, err := exec.LookPath("zenity")
	if err != nil {
		return nil
	}
	cmd := exec.Command(zenityBin, "--progress", "--pulsate", "--no-cancel", "--auto-close",
		"--title=FreeBSD Session",
		fmt.Sprintf("--text=Booting FreeBSD VM %q (waiting for SSH)...", name))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil
	}
	return func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	}
}

func (a *appContext) cmdGUI(defaultDistro string, args []string) error {
	beforeDash, afterDash, hasDash := splitDash(args)
	fs := flag.NewFlagSet("gui", flag.ContinueOnError)
	backend := fs.String("backend", "xpra", "Seamless GUI backend: xpra|waypipe|x11")
	if err := fs.Parse(beforeDash); err != nil {
		return err
	}
	name := defaultDistro
	appArgs := afterDash
	rest := fs.Args()
	if hasDash {
		if len(rest) > 0 {
			name = rest[0]
		}
	} else {
		if len(rest) > 0 && a.mgr.Exists(rest[0]) {
			name = rest[0]
			appArgs = rest[1:]
		} else {
			appArgs = rest
		}
	}
	inst, paths, err := a.ensureRunningAndReady(name)
	if err != nil {
		return err
	}
	return gui.LaunchSeamlessApp(context.Background(), inst, paths, *backend, appArgs)
}

func (a *appContext) cmdDotfiles(defaultDistro string, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: bsdctl dotfiles <init|link|validate> ...")
	}
	switch args[0] {
	case "init":
		target := filepath.Join(a.dataDir, "dotfiles-bsd")
		if len(args) > 1 {
			target = args[1]
		}
		if err := dotfiles.ScaffoldFreeBSDI3(target); err != nil {
			return err
		}
		fmt.Printf("Scaffolded FreeBSD i3 rice starter in %s\n", target)
		return nil
	case "link":
		var name, guestDir string
		switch len(args[1:]) {
		case 1:
			name, guestDir = defaultDistro, args[1]
		case 2:
			name, guestDir = args[1], args[2]
		default:
			return errors.New("usage: bsdctl dotfiles link [name] <guestDotfilesDir>")
		}
		inst, paths, err := a.ensureRunningAndReady(name)
		if err != nil {
			return err
		}
		if err := dotfiles.LinkInGuest(context.Background(), inst, paths, guestDir); err != nil {
			return err
		}
		fmt.Printf("Linked dotfiles from %s into %q ~/.config\n", guestDir, name)
		return nil
	case "validate":
		name := defaultDistro
		if len(args) > 1 {
			name = args[1]
		}
		inst, paths, err := a.ensureRunningAndReady(name)
		if err != nil {
			return err
		}
		if err := dotfiles.ValidateI3(context.Background(), inst, paths); err != nil {
			return err
		}
		fmt.Printf("i3 config valid on %q\n", name)
		return nil
	default:
		return fmt.Errorf("unknown dotfiles subcommand %q", args[0])
	}
}

func (a *appContext) cmdHostAgent(args []string) error {
	if len(args) < 1 {
		return errors.New("usage: bsdctl hostagent <name>")
	}
	name := args[0]
	inst, paths, err := a.mgr.Load(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(paths.Dir, 0o755); err != nil {
		return err
	}
	logOut := io.Writer(os.Stderr)
	if f, err := os.OpenFile(paths.HostAgentLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		defer f.Close()
		logOut = f
	}
	agent := hostagent.New(inst, paths, a.cfg, logOut)
	return agent.Run(context.Background())
}

func splitDash(args []string) (before, after []string, found bool) {
	for idx, a := range args {
		if a == "--" {
			return args[:idx], args[idx+1:], true
		}
	}
	return args, nil, false
}
