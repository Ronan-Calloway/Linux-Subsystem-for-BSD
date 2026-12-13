**English** | [Bahasa Indonesia](README.id.md)

# bsdctl

A lightweight **WSL 2-style CLI and background supervisor** for running **FreeBSD 14.4** seamlessly on Linux **KVM/QEMU** — featuring automatic port-forwarding, dynamic memory ballooning, host-guest file sharing, optional shell login password prompts, and dual GUI integration (SPICE desktop, native full-screen `Xwayland`/Display Manager session, and seamless single-app windows).

Built 100% with the Go standard library (`CGO_ENABLED=0`) and zero external Go module dependencies.

---

## Key Features

* **WSL 2-style CLI Workflow:** Run `bsdctl` to auto-start the default VM and open a shell, or `bsdctl -- <cmd>` to execute FreeBSD commands straight from your Linux terminal (preserving working directory or syncing on demand with `--sync`).
* **Copy-on-Write Storage (`qcow2` + `discard=unmap`):** Base FreeBSD images remain untouched while per-instance overlays grow on demand.
* **Guest Agent & Real-time Auto Port-Forwarding:** Cross-compiled `bsd-guest-agent` (`GOOS=freebsd GOARCH=amd64`) runs as a FreeBSD `rc.d` service, streams listening TCP ports via `sockstat`, and instructs `bsdctl hostagent` to bind/unbind SSH tunnels on host `127.0.0.1` automatically (skipping X11 proxy ports `6000`–`6063`).
* **Dynamic Memory Ballooning:** `hostagent` monitors FreeBSD `v_free_count` / `v_inactive_count` and adjusts QEMU's VirtIO balloon (`balloon <MB>`) every 5 seconds — keeping idle host RAM around ~1 GiB while expanding up to the configured limit under load.
* **File Sharing Without Host `sshd` or Root:** Reverse-SSHFS pipes the host's `sftp-server` into FreeBSD `sshfs -o slave`, plus instant two-way `tar` over SSH (`bsdctl sync` / `bsdctl --sync`).
* **Optional Shell Password Prompt:** Enable `"shellLoginPrompt": true` in `~/.config/bsdctl/config.json` to prompt for the guest user's password on interactive `bsdctl` / `bsdctl shell` while keeping `hostagent` and `bsdctl -- <cmd>` automated via SSH keys.
* **Three GUI Modes:**
  1. **Windowed Desktop (SPICE/GTK/VNC):** `bsdctl desktop` opens `remote-viewer` (`Ctrl+Alt` releases pointer).
  2. **Native Fullscreen Takeover & Display Manager Session:** `bsdctl switch` launches a fullscreen `Xwayland` (`-host-grab`) display at native monitor resolution from Wayland, or `bsdctl session --install-dm` adds a **FreeBSD i3** entry to your Display Manager (`/usr/share/xsessions/freebsd-i3.desktop`).
  3. **Seamless Single-App Windows (WSLg-style):** `bsdctl gui --backend x11|xpra|waypipe -- <app>` opens individual FreeBSD GUI apps directly on your host desktop.

---

## Architecture

* **`cmd/bsdctl`**: Host CLI (`bsdctl`) and per-instance background daemon (`bsdctl hostagent`).
* **`cmd/bsd-guest-agent`**: Static FreeBSD `rc.d` daemon (`GOOS=freebsd GOARCH=amd64`) monitoring listening TCP ports via `sockstat`.
* **`internal/instance`**: `qcow2` copy-on-write overlays, instance metadata (`instance.json`), PID tracking, and SSH port allocation.
* **`internal/qemu`**: QEMU `q35` + KVM argument builder (`virtio-blk` with `discard=unmap`, `virtio-net-pci`, `virtio-rng-pci`, `virtio-balloon-pci`, SPICE/GTK/VNC) and UNIX HMP `monitor.sock` control.
* **`internal/sshutil`**: Multiplexed OpenSSH (`ControlMaster`), PTY shell/exec with optional password prompt (`PubkeyAuthentication=no`), and dynamic `-O forward` / `-O cancel` tunneling.
* **`internal/provision`**: Auto-bootstrap via `nuageinit` `cidata.iso` (`xorriso`), `serial.sock` automation, SSH bootstrap (`doas`, `PerSourcePenalties no`, `hw.memtest.tests="0"`), and `bsd-guest-agent` deployment.
* **`internal/fileshare`**: Reverse-SSHFS, `mount_nfs` helper, host-to-guest CWD mapping, and `tar` over SSH sync.
* **`internal/hostagent`**: Background supervisor handling real-time port forwarding, dynamic VirtIO ballooning, auto-mounts, and host suspend/resume clock sync.
* **`internal/gui` & `internal/dotfiles`**: SPICE/GTK/VNC viewer, `Xwayland`/Display Manager native `i3` sessions (with X11 boot splash), seamless single-app runners, and FreeBSD `i3` dotfiles scaffolding.

---

## Prerequisites & Cross-Distro Installation

Required host tools:
* **Go** (`>= 1.22`) — to build `bsdctl` and cross-compile `bsd-guest-agent`
* **QEMU + KVM** (`qemu-system-x86_64`, `qemu-img`, `/dev/kvm`)
* **OpenSSH client** (`ssh`, `scp`) and **`sftp-server`** (for reverse-SSHFS)
* **`xorriso`** (to generate `cidata.iso` for cloud-init FreeBSD images)
* **Optional GUI tools:** `virt-viewer` (`remote-viewer` for SPICE), `xorg-xwayland` + `xorg-xauth` + `xorg-xsetroot` + `feh` + `zenity` (for `bsdctl switch` / `session`), `xpra` or `waypipe` (for `--backend xpra|waypipe`)

### Arch Linux / CachyOS
```sh
sudo pacman -S --needed go qemu-desktop openssh xorriso virt-viewer xorg-xwayland xorg-xauth xorg-xsetroot feh zenity
```

### Debian / Ubuntu
```sh
sudo apt update
sudo apt install -y golang-go qemu-system-x86 qemu-utils openssh-client xorriso virt-viewer xwayland xauth x11-xserver-utils feh zenity
```
*(Ensure `/usr/lib/openssh/sftp-server` is present via `openssh-sftp-server`: `sudo apt install -y openssh-sftp-server`.)*

### Fedora
```sh
sudo dnf install -y golang qemu-system-x86 qemu-img openssh-clients openssh-server xorriso virt-viewer xorg-x11-server-Xwayland xorg-x11-xauth xsetroot feh zenity
```

### openSUSE Tumbleweed / Leap
```sh
sudo zypper install -y go qemu-x86 qemu-tools openssh xorriso virt-viewer xwayland xauth xsetroot feh zenity
```

### NixOS
Add the required packages in `/etc/nixos/configuration.nix` (or test via `nix-shell`):
```nix
# Inside environment.systemPackages:
pkgs.go
pkgs.qemu_kvm
pkgs.openssh
pkgs.xorriso
pkgs.virt-viewer
pkgs.xwayland
pkgs.xorg.xauth
pkgs.xorg.xsetroot
pkgs.feh
pkgs.zenity
```
And enable KVM/libvirt permissions for your user:
```nix
users.users.<your-user>.extraGroups = [ "kvm" ];
```
*(Because NixOS does not place `sftp-server` under `/usr/lib/ssh/sftp-server`, export `BSDCTL_SFTP_SERVER="$(command -v sftp-server || find /nix/store -maxdepth 3 -name sftp-server 2>/dev/null | head -n1)"` if using reverse-SSHFS.)*

### Enable `/dev/kvm` and SSH Key (All Linux Distros)
```sh
sudo usermod -aG kvm "$USER"   # log out and back in if /dev/kvm is not already accessible
test -f ~/.ssh/id_ed25519 || ssh-keygen -t ed25519 -N "" -f ~/.ssh/id_ed25519
```

---

## Windows (PowerShell) Compatibility

**Native Windows / PowerShell is NOT supported.** `bsdctl` relies directly on Linux `/dev/kvm`, UNIX domain sockets (`monitor.sock`, `serial.sock`, `spice.sock`, `ssh_control.sock`), POSIX process signaling, `Xwayland`, and `sftp-server`.

If you want to use it from Windows:
1. Enable **WSL 2** with **nested virtualization** (`nestedVirtualization=true` in `%UserProfile%\.wslconfig`) so `/dev/kvm` is exposed inside your Linux WSL 2 distro.
2. Build and install `bsdctl` inside WSL 2 following the Linux instructions above.
3. Invoke commands from Windows PowerShell via `wsl`:
   ```powershell
   wsl bsdctl -- uname -a
   wsl bsdctl shell
   ```

---

## Step-by-Step Setup

### 1. Prepare Workspace & Base FreeBSD Image
Create a workspace directory (e.g., `~/bsd-vm`) containing `images/`:
```sh
mkdir -p ~/bsd-vm/images
cd ~/bsd-vm/images
curl -LO https://download.freebsd.org/ftp/releases/VM-IMAGES/14.4-RELEASE/amd64/Latest/FreeBSD-14.4-RELEASE-amd64.qcow2.xz
xz -d FreeBSD-14.4-RELEASE-amd64.qcow2.xz
```
*(Never boot the base `.qcow2` directly; `bsdctl` automatically creates copy-on-write overlays per instance.)*

### 2. Build & Install `bsdctl`
```sh
git clone https://github.com/Ronan-Calloway/Linux-Subsystem-for-BSD.git
cd Linux-Subsystem-for-BSD
make test
make install
```
This installs:
* `~/.local/bin/bsdctl` (ensure `~/.local/bin` is in your `PATH`)
* `~/.local/share/bsdctl/bsd-guest-agent`

### 3. Configure Global Data Directory (Run `bsdctl` From Anywhere)
Create `~/.config/bsdctl/config.json` pointing `dataDir` to the folder holding `images/` and `instances/`:
```json
{
  "defaultInstance": "default",
  "dataDir": "/home/YOUR_USER/bsd-vm",
  "defaultCPUs": 4,
  "defaultMemoryMB": 6144,
  "defaultUser": "YOUR_USER",
  "defaultGUIBackend": "spice",
  "defaultAudioBackend": "pa",
  "ignoredForwardPorts": [22, 47391],
  "shellLoginPrompt": false
}
```
*(Alternatively, export `BSDCTL_HOME=/home/YOUR_USER/bsd-vm`.)*

### 4. Create, Start & Provision Your First Instance
```sh
bsdctl create default --cpus 4 --memory 6144 --disk-size 25 --gui spice
bsdctl start default
bsdctl provision default --mode serial --deploy-agent
```
*(If using a `BASIC-CLOUDINIT` FreeBSD image instead of the standard VM image, pass `--provision-cidata` to `bsdctl create`.)*

---

## Usage Reference

> **Note on CLI flags:** Go's standard `flag` parser stops at the first non-flag argument. Always put flags **before** positional arguments (e.g., `bsdctl start --gui spice default`, `bsdctl mount --mode sshfs default ~/src ~/mnt`).

### Shell & Command Execution
```sh
bsdctl                       # Auto-start default VM & open interactive shell
bsdctl -- uname -a           # Run a command in FreeBSD from host Linux
bsdctl --sync -- make        # Sync host CWD -> guest, run command, pull changes back
bsdctl shell dev             # Open shell in a specific instance
```
Set `"shellLoginPrompt": true` in `~/.config/bsdctl/config.json` (and set a guest password with `bsdctl -- doas passwd "$USER"`) if you want `bsdctl` / `bsdctl shell` to require a login password while keeping `bsdctl start`, `hostagent`, and `bsdctl -- <cmd>` automated.

### Instance Lifecycle & Monitoring
```sh
bsdctl list
bsdctl status default
bsdctl stop default
bsdctl terminate default
bsdctl set-default dev
bsdctl delete dev
bsdctl ports default         # Show auto-forwarded TCP ports (127.0.0.1:<port>)
```

### File Sharing
* **Reverse-SSHFS** (requires `doas pkg install -y fusefs-sshfs`, `kldload fusefs`, `sysctl vfs.usermount=1`, and a user-owned guest mountpoint such as `~/host`):
  ```sh
  bsdctl mount --mode sshfs default ~/Projects ~/host
  ```
* **Directory Tar Sync (zero FUSE required):**
  ```sh
  bsdctl sync default ~/Projects ~/projects
  bsdctl sync --pull default ~/Projects ~/projects
  ```

### GUI Modes
* **SPICE Desktop Window:**
  ```sh
  bsdctl start --gui spice default
  bsdctl desktop default
  ```
  Press **`Ctrl+Alt`** inside `remote-viewer` to release the mouse/keyboard grab.

* **Native Fullscreen Takeover (from Wayland) & Display Manager Login Session:**
  ```sh
  bsdctl switch                        # Fullscreen Xwayland session from Wayland
  bsdctl switch --windowed default     # Windowed Xwayland session
  bsdctl session --install-dm          # Install /usr/share/xsessions/freebsd-i3.desktop
  ```
  Exit back to your host compositor (or Display Manager login) instantly with **`Super+Escape`**, **`Ctrl+Alt+BackSpace`**, or the **`⏻`** button on the bar.

* **Seamless Single App (WSLg-style):**
  ```sh
  bsdctl gui --backend x11 default -- firefox
  bsdctl gui --backend xpra default -- alacritty
  ```
  *(For `--backend x11`, ensure `X11Forwarding yes` is enabled in guest `/etc/ssh/sshd_config` and `xauth` is installed.)*

* **Dotfiles Scaffolding (`i3`, `polybar`, `rofi`, `picom`, `dunst`, `alacritty`):**
  ```sh
  bsdctl dotfiles init ~/bsd-vm/dotfiles-bsd
  bsdctl sync default ~/bsd-vm/dotfiles-bsd ~/.dotfiles-bsd
  bsdctl dotfiles link default ~/.dotfiles-bsd
  bsdctl dotfiles validate default
  ```

---

## Troubleshooting & Tips

* **VM stuck in Single-User Mode after unclean power off:** Connect to `instances/<name>/serial.sock`, run `fsck -y`, reboot, and enable automatic repair inside FreeBSD:
  ```sh
  bsdctl -- doas sysrc fsck_y_enable="YES" background_fsck="NO"
  ```
* **Instant disk expansion on first boot:** Standard FreeBSD `.qcow2` images only allocate ~4.8 GiB for `/`. Pass `--disk-size 25` on `bsdctl create` (or `qemu-img resize`) and expand GPT partition 4 inside FreeBSD (`gpart recover vtbd0 && gpart resize -i 4 vtbd0 && growfs -y /dev/gpt/rootfs`).
* **Xorg in FreeBSD (`startx` over SSH / QEMU):** Install `xorg` without `xf86-video-qxl` (uses stable `scfb` instead of segfaulting `spiceqxl_drv.so`) and configure `/usr/local/etc/X11/Xwrapper.config` with `allowed_users=anybody` and `needs_root_rights=yes`.

---

## Credits & Inspiration

Architecture and workflow concepts (`hostagent`, `cidata` provisioning, copy-on-write `qcow2` overlays) were inspired by [**Lima (`lima-vm`)**](https://github.com/lima-vm/lima) (Apache License 2.0).

## License

Licensed under the **GNU General Public License v3.0** — see [LICENSE](LICENSE).
