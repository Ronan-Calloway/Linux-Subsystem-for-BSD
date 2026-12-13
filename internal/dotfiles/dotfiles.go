// Package dotfiles scaffolds FreeBSD 14.4 i3 rice configs editable from the host and links them into the guest.
package dotfiles

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ronancalloway/bsdctl/internal/instance"
	"github.com/ronancalloway/bsdctl/internal/sshutil"
)

// ScaffoldFreeBSDI3 creates a FreeBSD-compatible i3 + polybar + picom + rofi starter kit in targetDir.
func ScaffoldFreeBSDI3(targetDir string) error {
	files := map[string]struct {
		content string
		perm    os.FileMode
	}{
		"i3/config": {
			perm:    0o644,
			content: i3ConfigContent,
		},
		"polybar/config.ini": {
			perm:    0o644,
			content: polybarConfigContent,
		},
		"polybar/launch.sh": {
			perm:    0o755,
			content: polybarLaunchScript,
		},
		"polybar/bsd-sysinfo.sh": {
			perm:    0o755,
			content: polybarSysinfoScript,
		},
		"picom/picom.conf": {
			perm:    0o644,
			content: picomConfigContent,
		},
		"rofi/config.rasi": {
			perm:    0o644,
			content: rofiConfigContent,
		},
		"xinitrc": {
			perm:    0o755,
			content: xinitrcContent,
		},
		"install-freebsd-i3.sh": {
			perm:    0o755,
			content: installFreeBSDI3Script,
		},
	}

	for relPath, spec := range files {
		fullPath := filepath.Join(targetDir, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(fullPath, []byte(spec.content), spec.perm); err != nil {
			return err
		}
	}
	return nil
}

// LinkInGuest symlinks shared host dotfiles into FreeBSD ~/.config/* while keeping ~/.cache and ~/.Xauthority local.
func LinkInGuest(ctx context.Context, inst *instance.InstanceConfig, paths instance.Paths, guestDotfilesDir string) error {
	qDir := sshutil.ShellQuote(strings.TrimRight(guestDotfilesDir, "/"))
	cmd := fmt.Sprintf(`set -e
DOTS=%s
mkdir -p "$HOME/.config"
for name in i3 polybar picom rofi alacritty dunst wallpapers; do
  src="$DOTS/$name"
  dst="$HOME/.config/$name"
  if [ -e "$src" ]; then
    if [ -e "$dst" ] && [ ! -L "$dst" ]; then
      mv "$dst" "$dst.bak.$(date +%%s)"
    fi
    ln -sfn "$src" "$dst"
  fi
done
if [ -f "$DOTS/xinitrc" ]; then
  if [ -f "$HOME/.xinitrc" ] && [ ! -L "$HOME/.xinitrc" ]; then
    mv "$HOME/.xinitrc" "$HOME/.xinitrc.bak.$(date +%%s)"
  fi
  ln -sfn "$DOTS/xinitrc" "$HOME/.xinitrc"
fi`, qDir)

	out, err := sshutil.Output(ctx, inst, paths, cmd)
	if err != nil {
		return fmt.Errorf("link dotfiles failed: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}

// ValidateI3 runs `i3 -C` inside the FreeBSD guest to verify the active i3 configuration syntax.
func ValidateI3(ctx context.Context, inst *instance.InstanceConfig, paths instance.Paths) error {
	out, err := sshutil.Output(ctx, inst, paths, `i3 -C -c "$HOME/.config/i3/config"`)
	if err != nil {
		return fmt.Errorf("i3 config validation failed: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}

const i3ConfigContent = `# FreeBSD 14.4 VM i3 configuration (editable from host)
set $mod Mod4

font pango:monospace 10

# Gaps & clean borders
gaps inner 8
gaps outer 4
default_border pixel 2
default_floating_border pixel 2

# Colors
client.focused          #89b4fa #1e1e2e #cdd6f4 #89b4fa   #89b4fa
client.unfocused        #313244 #181825 #a6adc8 #313244   #313244

floating_modifier $mod

# Applications
bindsym $mod+Return exec alacritty
bindsym $mod+d exec rofi -show drun
bindsym $mod+Shift+q kill

# FreeBSD mixer audio keys
bindsym XF86AudioRaiseVolume exec mixer vol=+5%
bindsym XF86AudioLowerVolume exec mixer vol=-5%
bindsym XF86AudioMute exec mixer vol.mute=^

# Focus & move
bindsym $mod+h focus left
bindsym $mod+j focus down
bindsym $mod+k focus up
bindsym $mod+l focus right
bindsym $mod+Shift+h move left
bindsym $mod+Shift+j move down
bindsym $mod+Shift+k move up
bindsym $mod+Shift+l move right

# Layout
bindsym $mod+b split h
bindsym $mod+v split v
bindsym $mod+f fullscreen toggle
bindsym $mod+Shift+space floating toggle
bindsym $mod+Shift+c reload
bindsym $mod+Shift+r restart
bindsym $mod+Shift+e exec "i3-nagbar -t warning -m 'Exit i3?' -B 'Yes' 'i3-msg exit'"

# Workspaces
bindsym $mod+1 workspace number 1
bindsym $mod+2 workspace number 2
bindsym $mod+3 workspace number 3
bindsym $mod+4 workspace number 4
bindsym $mod+Shift+1 move container to workspace number 1
bindsym $mod+Shift+2 move container to workspace number 2
bindsym $mod+Shift+3 move container to workspace number 3
bindsym $mod+Shift+4 move container to workspace number 4

# Autostart
exec_always --no-startup-id $HOME/.config/polybar/launch.sh
exec --no-startup-id picom --config $HOME/.config/picom/picom.conf -b
exec --no-startup-id dunst
`

const polybarConfigContent = `[colors]
background = #1e1e2e
foreground = #cdd6f4
primary = #89b4fa
secondary = #a6e3a1
alert = #f38ba8

[bar/main]
width = 100%
height = 28pt
radius = 6
background = ${colors.background}
foreground = ${colors.foreground}
padding-left = 1
padding-right = 2
module-margin = 1
font-0 = monospace:size=10;2

modules-left = i3
modules-center = date
modules-right = sysinfo

[module/i3]
type = internal/i3
pin-workspaces = true
label-focused = %index%
label-focused-background = ${colors.primary}
label-focused-foreground = #11111b
label-focused-padding = 2
label-unfocused = %index%
label-unfocused-padding = 2

[module/sysinfo]
type = custom/script
exec = $HOME/.config/polybar/bsd-sysinfo.sh
interval = 3

[module/date]
type = internal/date
interval = 5
date = %Y-%m-%d %H:%M
label = %date%
`

const polybarLaunchScript = `#!/bin/sh
pkill -x polybar >/dev/null 2>&1 || true
while pgrep -x polybar >/dev/null 2>&1; do sleep 0.2; done
polybar main >/tmp/polybar.log 2>&1 &
`

const polybarSysinfoScript = `#!/bin/sh
# FreeBSD-native system stats (no Linux /proc dependencies)
load="$(sysctl -n vm.loadavg | awk '{print $2}')"
pagesize="$(sysctl -n hw.pagesize)"
active_pages="$(sysctl -n vm.stats.vm.v_active_count)"
mem_mb="$(awk -v p="$pagesize" -v a="$active_pages" 'BEGIN { printf "%.0f", (p * a) / 1048576 }')"
printf 'BSD load:%s mem:%sMiB\n' "$load" "$mem_mb"
`

const picomConfigContent = `# VM-friendly picom settings for FreeBSD QEMU (2D/xrender)
backend = "xrender";
vsync = false;
shadow = true;
shadow-radius = 8;
shadow-opacity = 0.35;
fading = false;
corner-radius = 6;
`

const rofiConfigContent = `configuration {
  modi: "drun,run,window";
  show-icons: false;
  font: "monospace 11";
}
`

const xinitrcContent = `#!/bin/sh
if command -v spice-vdagent >/dev/null 2>&1; then
  spice-vdagent >/dev/null 2>&1 &
fi
exec i3
`

const installFreeBSDI3Script = `#!/bin/sh
set -eu

doas pkg update
doas pkg install -y xorg i3 polybar rofi picom dunst alacritty feh

doas mkdir -p /usr/local/etc/X11
printf 'allowed_users=anybody\nneeds_root_rights=yes\n' | doas tee /usr/local/etc/X11/Xwrapper.config >/dev/null

doas sysrc dbus_enable="YES"
doas service dbus start || true

echo "FreeBSD i3 desktop packages installed. Run 'bsdctl dotfiles link' then 'bsdctl desktop --start-x'."
`
