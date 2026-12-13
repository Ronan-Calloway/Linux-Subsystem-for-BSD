// Command bsdctl provides a WSL 2-style CLI and background supervisor for FreeBSD on KVM/QEMU.
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/ronancalloway/bsdctl/internal/config"
	"github.com/ronancalloway/bsdctl/internal/instance"
)

const version = "0.1.0"

type appContext struct {
	cfg     config.GlobalConfig
	dataDir string
	mgr     *instance.Manager
}

func newAppContext() *appContext {
	cfg, _ := config.LoadGlobal()
	dataDir := config.ResolveDataDir(cfg)
	mgr := instance.NewManager(dataDir, cfg)
	return &appContext{
		cfg:     cfg,
		dataDir: dataDir,
		mgr:     mgr,
	}
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	app := newAppContext()

	if len(args) == 0 {
		return handleErr(app.cmdShell(app.cfg.DefaultInstance))
	}

	// Support WSL-style top-level flags: `bsdctl -d <name> [-- ...]`, `bsdctl -- <cmd>`
	distro := app.cfg.DefaultInstance
	syncExec := false
	i := 0
	for i < len(args) {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			printUsage()
			return 0
		case arg == "-V" || arg == "--version":
			fmt.Printf("bsdctl %s\n", version)
			return 0
		case arg == "-d" || arg == "--distro":
			if i+1 >= len(args) {
				return handleErr(fmt.Errorf("flag %s requires an instance name", arg))
			}
			distro = args[i+1]
			i += 2
			continue
		case strings.HasPrefix(arg, "--distro="):
			distro = strings.TrimPrefix(arg, "--distro=")
			i++
			continue
		case arg == "--sync":
			syncExec = true
			i++
			continue
		case arg == "--":
			cmdArgs := args[i+1:]
			code, err := app.cmdExec(distro, cmdArgs, syncExec, false)
			if err != nil && code == 0 {
				code = 1
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
			}
			return code
		}
		break
	}

	if i >= len(args) {
		return handleErr(app.cmdShell(distro))
	}

	sub := args[i]
	rest := args[i+1:]

	switch sub {
	case "help":
		printUsage()
		return 0
	case "version":
		fmt.Printf("bsdctl %s\n", version)
		return 0
	case "create":
		return handleErr(app.cmdCreate(rest))
	case "start":
		return handleErr(app.cmdStart(rest))
	case "stop", "shutdown":
		return handleErr(app.cmdStop(rest))
	case "terminate":
		return handleErr(app.cmdTerminate(rest))
	case "list", "ls":
		return handleErr(app.cmdList())
	case "status":
		return handleErr(app.cmdStatus(rest))
	case "shell":
		name := app.cfg.DefaultInstance
		if len(rest) > 0 {
			name = rest[0]
		}
		return handleErr(app.cmdShell(name))
	case "exec":
		code, err := app.cmdExecSubcommand(distro, rest)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			if code == 0 {
				code = 1
			}
		}
		return code
	case "delete", "rm":
		return handleErr(app.cmdDelete(rest))
	case "set-default":
		return handleErr(app.cmdSetDefault(rest))
	case "provision":
		return handleErr(app.cmdProvision(rest))
	case "mount":
		return handleErr(app.cmdMount(distro, rest))
	case "umount":
		return handleErr(app.cmdUmount(distro, rest))
	case "sync":
		return handleErr(app.cmdSync(distro, rest))
	case "ports":
		return handleErr(app.cmdPorts(distro, rest))
	case "desktop":
		return handleErr(app.cmdDesktop(distro, rest))
	case "session", "switch":
		return handleErr(app.cmdSession(distro, rest))
	case "gui":
		return handleErr(app.cmdGUI(distro, rest))
	case "dotfiles":
		return handleErr(app.cmdDotfiles(distro, rest))
	case "hostagent":
		return handleErr(app.cmdHostAgent(rest))
	default:
		return handleErr(fmt.Errorf("unknown command %q (run 'bsdctl help')", sub))
	}
}

func handleErr(err error) int {
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func printUsage() {
	fmt.Print(`bsdctl - WSL 2-style FreeBSD manager on KVM/QEMU

WSL-style shortcuts:
  bsdctl                             Start default VM (if stopped) & open shell in current dir
  bsdctl -d <name>                   Start named VM (if stopped) & open shell
  bsdctl [-d <name>] [--sync] -- CMD Run command seamlessly in VM (with CWD or tar sync)

Instance Lifecycle:
  bsdctl create <name> [--cpus N] [--memory MB] [--disk-size GB] [--from SRC] [--gui spice|gtk|vnc|none] [--provision-cidata]
  bsdctl start [name] [--gui spice|gtk|vnc|none] [--no-agent] [--wait]
  bsdctl stop [name] [--timeout SEC]
  bsdctl terminate [name]
  bsdctl list | ls
  bsdctl status [name]
  bsdctl shell [name]
  bsdctl exec [name] [--sync] [--tty] -- <cmd...>
  bsdctl delete <name> [--force]
  bsdctl set-default <name>

Provisioning, Sharing & WSL 2 Daemon:
  bsdctl provision [name] [--mode ssh|serial|cidata] [--deploy-agent]
  bsdctl mount [name] <hostDir> <guestDir> [--mode sshfs|nfs] [--ro] [--persist]
  bsdctl umount [name] <guestDir>
  bsdctl sync [name] [hostDir] [guestDir] [--pull]
  bsdctl ports [name]

Desktop & GUI (Option A + Option B + Native Session):
  bsdctl desktop [name] [--start-x]                   Full desktop window (SPICE/GTK/VNC)
  bsdctl session [name] [--windowed] [--install-dm]   Switch to native-res FreeBSD i3 desktop (Xwayland/DM)
  bsdctl switch [name]                                Alias for 'bsdctl session'
  bsdctl gui [name] [--backend xpra|waypipe|x11] -- <app...>   Seamless single app (WSLg-style)
  bsdctl dotfiles init [dir]                          Scaffold FreeBSD i3 rice starter on host
  bsdctl dotfiles link [name] <guestDotfilesDir>      Symlink host dotfiles into guest ~/.config
  bsdctl dotfiles validate [name]                     Run i3 -C inside FreeBSD guest
`)
}
