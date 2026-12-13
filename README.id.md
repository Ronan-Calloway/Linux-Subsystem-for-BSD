[English](README.md) | **Bahasa Indonesia**

# bsdctl

CLI dan daemon supervisor ringan **bergaya WSL 2** untuk menjalankan **FreeBSD 14.4** secara *seamless* di atas **Linux KVM/QEMU** — lengkap dengan auto port-forwarding, dynamic memory ballooning, file sharing host-guest, opsi prompt password saat masuk shell, serta 3 mode GUI (desktop SPICE, sesi layar penuh native `Xwayland`/Display Manager, dan single-app ala WSLg).

Dibangun 100% menggunakan Go standard library (`CGO_ENABLED=0`) tanpa dependensi modul Go eksternal.

---

## Fitur Utama

* **Alur Kerja CLI ala WSL 2:** Cukup jalankan `bsdctl` untuk menyalakan VM default (jika mati) dan masuk shell, atau `bsdctl -- <perintah>` untuk mengeksekusi perintah FreeBSD langsung dari terminal Linux (mendukung mapping CWD atau sinkronisasi instan `--sync`).
* **Storage Copy-on-Write (`qcow2` + `discard=unmap`):** Base image FreeBSD asli tetap bersih karena setiap instance memakai overlay *thin-provisioned*.
* **Guest Agent & Auto Port-Forwarding Real-Time:** `bsd-guest-agent` (hasil *cross-compile* `GOOS=freebsd GOARCH=amd64`) berjalan sebagai service `rc.d` di FreeBSD, memantau port TCP listening lewat `sockstat`, lalu `bsdctl hostagent` otomatis membuka/menutup tunnel SSH di `127.0.0.1` host (port X11 `6000`–`6063` otomatis dilewati).
* **Dynamic Memory Ballooning:** `hostagent` membaca `v_free_count` / `v_inactive_count` FreeBSD setiap 5 detik dan mengatur target `balloon <MB>` QEMU secara dinamis — RAM host saat idle turun ke ~1 GiB dan otomatis mengembang hingga batas RAM saat ada beban kerja.
* **File Sharing Tanpa `sshd` atau Root di Host:** Reverse-SSHFS mengalirkan `sftp-server` host ke `sshfs -o slave` di FreeBSD, ditambah sinkronisasi dua arah `tar` over SSH (`bsdctl sync` / `bsdctl --sync`).
* **Prompt Password Opsional Saat Masuk Shell:** Aktifkan `"shellLoginPrompt": true` di `~/.config/bsdctl/config.json` jika ingin `bsdctl` / `bsdctl shell` meminta password login terlebih dulu, sementara `hostagent` dan `bsdctl -- <perintah>` tetap otomatis memakai SSH key.
* **Tiga Mode GUI:**
  1. **Jendela Desktop (SPICE/GTK/VNC):** `bsdctl desktop` membuka `remote-viewer` (tekan `Ctrl+Alt` untuk melepas kursor).
  2. **Sesi Desktop Layar Penuh Native & Display Manager:** `bsdctl switch` membuka sesi `Xwayland` fullscreen (`-host-grab`) pada resolusi monitor asli dari Wayland, atau `bsdctl session --install-dm` memasang opsi login **FreeBSD i3** di Display Manager (`/usr/share/xsessions/freebsd-i3.desktop`).
  3. **Seamless Single-App (ala WSLg):** `bsdctl gui --backend x11|xpra|waypipe -- <app>` menampilkan aplikasi GUI FreeBSD langsung di desktop host Linux Anda.

---

## Arsitektur

* **`cmd/bsdctl`**: Host CLI (`bsdctl`) dan daemon supervisor per-instance (`bsdctl hostagent`).
* **`cmd/bsd-guest-agent`**: Service `rc.d` statis untuk FreeBSD (`GOOS=freebsd GOARCH=amd64`) pemantau port via `sockstat`.
* **`internal/instance`**: Manajemen overlay `qcow2`, metadata `instance.json`, PID tracking, dan alokasi port SSH.
* **`internal/qemu`**: Pembangun argumen QEMU `q35` + KVM (`virtio-blk` dengan `discard=unmap`, `virtio-net-pci`, `virtio-rng-pci`, `virtio-balloon-pci`, SPICE/GTK/VNC) serta kontrol HMP `monitor.sock`.
* **`internal/sshutil`**: OpenSSH multiplexed (`ControlMaster`), shell/exec dengan PTY dan opsi prompt password (`PubkeyAuthentication=no`), serta dynamic port-forwarding `-O forward` / `-O cancel`.
* **`internal/provision`**: Auto-bootstrap lewat `nuageinit` `cidata.iso` (`xorriso`), otomasi `serial.sock`, SSH bootstrap (`doas`, `PerSourcePenalties no`, `hw.memtest.tests="0"`), dan deployment `bsd-guest-agent`.
* **`internal/fileshare`**: Reverse-SSHFS, helper `mount_nfs`, mapping CWD host-guest, dan sinkronisasi `tar` over SSH.
* **`internal/hostagent`**: Supervisor background untuk port-forwarding real-time, VirtIO ballooning dinamis, auto-mount, dan sinkronisasi jam setelah host suspend/resume.
* **`internal/gui` & `internal/dotfiles`**: Launcher desktop SPICE/GTK/VNC, sesi native `Xwayland`/Display Manager (dengan splash boot X11), runner seamless single-app, serta scaffolding dotfiles `i3` FreeBSD.

---

## Prasyarat & Instalasi Lintas Distro Linux

Paket yang dibutuhkan di host:
* **Go** (`>= 1.22`) — untuk kompilasi `bsdctl` dan *cross-compile* `bsd-guest-agent`
* **QEMU + KVM** (`qemu-system-x86_64`, `qemu-img`, `/dev/kvm`)
* **OpenSSH client** (`ssh`, `scp`) dan **`sftp-server`** (untuk reverse-SSHFS)
* **`xorriso`** (untuk membuat `cidata.iso` pada image FreeBSD cloud-init)
* **Opsional GUI:** `virt-viewer` (`remote-viewer` untuk SPICE), `xorg-xwayland` + `xorg-xauth` + `xorg-xsetroot` + `feh` + `zenity` (untuk `bsdctl switch` / `session`), `xpra` atau `waypipe` (untuk `--backend xpra|waypipe`)

### Arch Linux / CachyOS
```sh
sudo pacman -S --needed go qemu-desktop openssh xorriso virt-viewer xorg-xwayland xorg-xauth xorg-xsetroot feh zenity
```

### Debian / Ubuntu
```sh
sudo apt update
sudo apt install -y golang-go qemu-system-x86 qemu-utils openssh-client openssh-sftp-server xorriso virt-viewer xwayland xauth x11-xserver-utils feh zenity
```

### Fedora
```sh
sudo dnf install -y golang qemu-system-x86 qemu-img openssh-clients openssh-server xorriso virt-viewer xorg-x11-server-Xwayland xorg-x11-xauth xsetroot feh zenity
```

### openSUSE Tumbleweed / Leap
```sh
sudo zypper install -y go qemu-x86 qemu-tools openssh xorriso virt-viewer xwayland xauth xsetroot feh zenity
```

### NixOS
Tambahkan paket berikut di `/etc/nixos/configuration.nix` (atau coba lewat `nix-shell`):
```nix
# Di dalam environment.systemPackages:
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
Pastikan user Anda masuk grup `kvm`:
```nix
users.users.<nama-user>.extraGroups = [ "kvm" ];
```
*(Karena path `sftp-server` di NixOS tidak berada di `/usr/lib/ssh/sftp-server`, set environment `BSDCTL_SFTP_SERVER="$(command -v sftp-server || find /nix/store -maxdepth 3 -name sftp-server 2>/dev/null | head -n1)"` saat memakai reverse-SSHFS.)*

### Aktifkan `/dev/kvm` & Siapkan SSH Key (Semua Distro Linux)
```sh
sudo usermod -aG kvm "$USER"   # logout lalu login ulang jika /dev/kvm belum bisa diakses
test -f ~/.ssh/id_ed25519 || ssh-keygen -t ed25519 -N "" -f ~/.ssh/id_ed25519
```

---

## Dukungan Windows (PowerShell)

**Windows / PowerShell secara native TIDAK didukung.** `bsdctl` membutuhkan Linux `/dev/kvm`, UNIX domain socket (`monitor.sock`, `serial.sock`, `spice.sock`, `ssh_control.sock`), manajemen proses POSIX, `Xwayland`, dan `sftp-server`.

Jika ingin memakainya dari Windows:
1. Aktifkan **WSL 2** dengan **nested virtualization** (`nestedVirtualization=true` di `%UserProfile%\.wslconfig`) agar `/dev/kvm` tersedia di dalam distro Linux WSL 2.
2. Build dan install `bsdctl` di dalam WSL 2 mengikuti langkah Linux di atas.
3. Panggil perintahnya dari Windows PowerShell melalui `wsl`:
   ```powershell
   wsl bsdctl -- uname -a
   wsl bsdctl shell
   ```

---

## Panduan Pemasangan Langkah demi Langkah

### 1. Siapkan Workspace & Base Image FreeBSD
Buat folder kerja (misalnya `~/bsd-vm`) beserta subfolder `images/`:
```sh
mkdir -p ~/bsd-vm/images
cd ~/bsd-vm/images
curl -LO https://download.freebsd.org/ftp/releases/VM-IMAGES/14.4-RELEASE/amd64/Latest/FreeBSD-14.4-RELEASE-amd64.qcow2.xz
xz -d FreeBSD-14.4-RELEASE-amd64.qcow2.xz
```
*(Jangan boot file `.qcow2` master secara langsung; `bsdctl` otomatis membuat overlay copy-on-write per instance.)*

### 2. Build & Install `bsdctl`
```sh
git clone https://github.com/Ronan-Calloway/Linux-Subsystem-for-BSD.git
cd Linux-Subsystem-for-BSD
make test
make install
```
Binary akan dipasang ke:
* `~/.local/bin/bsdctl` (pastikan `~/.local/bin` masuk ke `PATH`)
* `~/.local/share/bsdctl/bsd-guest-agent`

### 3. Konfigurasi Global (Agar `bsdctl` Bisa Dipanggil dari Direktori Mana Saja)
Buat `~/.config/bsdctl/config.json` dengan `dataDir` mengarah ke folder yang berisi `images/` dan `instances/`:
```json
{
  "defaultInstance": "default",
  "dataDir": "/home/USER_ANDA/bsd-vm",
  "defaultCPUs": 4,
  "defaultMemoryMB": 6144,
  "defaultUser": "USER_ANDA",
  "defaultGUIBackend": "spice",
  "defaultAudioBackend": "pa",
  "ignoredForwardPorts": [22, 47391],
  "shellLoginPrompt": false
}
```
*(Alternatif lain: set environment variable `BSDCTL_HOME=/home/USER_ANDA/bsd-vm`.)*

### 4. Buat, Nyalakan & Provision Instance Pertama
```sh
bsdctl create default --cpus 4 --memory 6144 --disk-size 25 --gui spice
bsdctl start default
bsdctl provision default --mode serial --deploy-agent
```
*(Jika memakai image FreeBSD varian `BASIC-CLOUDINIT`, tambahkan `--provision-cidata` saat menjalankan `bsdctl create`.)*

---

## Panduan Penggunaan Lengkap

> **Catatan urutan flag CLI:** Parser standar `flag` di Go berhenti membaca flag pada argumen non-flag pertama. Selalu letakkan flag **sebelum** argumen posisi (contoh: `bsdctl start --gui spice default`, `bsdctl mount --mode sshfs default ~/src ~/mnt`).

### Shell & Eksekusi Perintah
```sh
bsdctl                       # Otomatis start VM default & masuk shell
bsdctl -- uname -a           # Jalankan perintah FreeBSD langsung dari terminal host
bsdctl --sync -- make        # Sync CWD ke guest, eksekusi perintah, lalu tarik perubahan balik
bsdctl shell dev             # Masuk shell instance tertentu
```
Set `"shellLoginPrompt": true` di `~/.config/bsdctl/config.json` (dan pasang password user guest via `bsdctl -- doas passwd "$USER"`) jika ingin `bsdctl` / `bsdctl shell` meminta password login terlebih dulu, sementara `bsdctl start`, `hostagent`, dan `bsdctl -- <cmd>` tetap berjalan otomatis dengan SSH key.

### Lifecycle & Monitoring VM
```sh
bsdctl list
bsdctl status default
bsdctl stop default
bsdctl terminate default
bsdctl set-default dev
bsdctl delete dev
bsdctl ports default         # Tampilkan port TCP yang otomatis ter-forward ke 127.0.0.1
```

### File Sharing
* **Reverse-SSHFS** (butuh `doas pkg install -y fusefs-sshfs`, `kldload fusefs`, `sysctl vfs.usermount=1`, serta direktori mountpoint di guest dimiliki oleh user seperti `~/host`):
  ```sh
  bsdctl mount --mode sshfs default ~/Projects ~/host
  ```
* **Sinkronisasi `tar` over SSH (tanpa FUSE):**
  ```sh
  bsdctl sync default ~/Projects ~/projects
  bsdctl sync --pull default ~/Projects ~/projects
  ```

### Mode GUI
* **Jendela Desktop SPICE:**
  ```sh
  bsdctl start --gui spice default
  bsdctl desktop default
  ```
  Tekan **`Ctrl+Alt`** di dalam `remote-viewer` untuk melepas kursor.

* **Sesi Fullscreen Native (dari Wayland) & Login Display Manager:**
  ```sh
  bsdctl switch                        # Masuk sesi Xwayland fullscreen dari Wayland
  bsdctl switch --windowed default     # Masuk sesi Xwayland mode jendela
  bsdctl session --install-dm          # Pasang /usr/share/xsessions/freebsd-i3.desktop
  ```
  Keluar instan kembali ke desktop host (atau layar login) menggunakan **`Super+Escape`**, **`Ctrl+Alt+BackSpace`**, atau klik ikon **`⏻`** di bar.

* **Seamless Single App (ala WSLg):**
  ```sh
  bsdctl gui --backend x11 default -- firefox
  bsdctl gui --backend xpra default -- alacritty
  ```
  *(Untuk `--backend x11`, pastikan `X11Forwarding yes` aktif di `/etc/ssh/sshd_config` FreeBSD dan `xauth` sudah terpasang.)*

* **Scaffolding Dotfiles (`i3`, `polybar`, `rofi`, `picom`, `dunst`, `alacritty`):**
  ```sh
  bsdctl dotfiles init ~/bsd-vm/dotfiles-bsd
  bsdctl sync default ~/bsd-vm/dotfiles-bsd ~/.dotfiles-bsd
  bsdctl dotfiles link default ~/.dotfiles-bsd
  bsdctl dotfiles validate default
  ```

---

## Pemecahan Masalah & Tips

* **VM berhenti di *Single-User Mode* setelah mati mendadak:** Hubungkan ke `instances/<nama>/serial.sock`, jalankan `fsck -y`, reboot, lalu aktifkan perbaikan otomatis saat boot di FreeBSD:
  ```sh
  bsdctl -- doas sysrc fsck_y_enable="YES" background_fsck="NO"
  ```
* **Memperluas disk `/` FreeBSD:** Image `.qcow2` standar bawaan hanya memiliki partisi `/` ~4.8 GiB. Gunakan `--disk-size 25` saat `bsdctl create` (atau `qemu-img resize`), lalu perluas partisi ke-4 GPT di dalam FreeBSD (`gpart recover vtbd0 && gpart resize -i 4 vtbd0 && growfs -y /dev/gpt/rootfs`).
* **Xorg di FreeBSD (`startx` lewat SSH / QEMU):** Pasang `xorg` tanpa `xf86-video-qxl` (memakai `scfb` yang stabil ketimbang `spiceqxl_drv.so` yang rawan segfault) serta isi `/usr/local/etc/X11/Xwrapper.config` dengan `allowed_users=anybody` dan `needs_root_rights=yes`.

---

## Kredit & Inspirasi

Konsep arsitektur (`hostagent`, provisioning `cidata`, dan overlay copy-on-write `qcow2`) terinspirasi oleh [**Lima (`lima-vm`)**](https://github.com/lima-vm/lima) (Apache License 2.0).

## Lisensi

Proyek ini dilisensikan di bawah **GNU General Public License v3.0** — lihat [LICENSE](LICENSE).

