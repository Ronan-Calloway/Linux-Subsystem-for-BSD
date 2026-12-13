package provision

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/ronancalloway/bsdctl/internal/sshutil"
)

// SerialBootstrap drives a first-boot root serial console session to configure networking, SSH, and user.
func SerialBootstrap(ctx context.Context, sockPath, user string, uid int, hostname string, pubKeys []string) error {
	conn, err := net.DialTimeout("unix", sockPath, 5*time.Second)
	if err != nil {
		return fmt.Errorf("connect serial socket %s: %w", sockPath, err)
	}
	defer conn.Close()

	// Wake console prompt.
	_, _ = io.WriteString(conn, "\n")

	if err := waitForAny(ctx, conn, []string{"login:", "# ", "$ "}, 90*time.Second); err != nil {
		return fmt.Errorf("serial login prompt timeout: %w", err)
	}

	_, _ = io.WriteString(conn, "root\n")
	if err := waitForAny(ctx, conn, []string{"# ", "Password:"}, 15*time.Second); err != nil {
		return fmt.Errorf("root shell prompt timeout: %w", err)
	}

	// Ensure DHCP networking is up on vtnet0 before running bootstrap script.
	netSetup := "sysrc ifconfig_vtnet0=DHCP >/dev/null 2>&1; service netif restart >/dev/null 2>&1 || dhclient vtnet0 >/dev/null 2>&1 || true\n"
	if _, err := io.WriteString(conn, netSetup); err != nil {
		return err
	}
	_ = waitForAny(ctx, conn, []string{"# "}, 20*time.Second)

	script := BuildBootstrapScript(user, uid, hostname, pubKeys)
	encoded := base64.StdEncoding.EncodeToString([]byte(script))
	cmd := fmt.Sprintf("printf '%%s' %s | b64decode -r | /bin/sh -s && echo __BSDCTL_PROVISION_DONE__\n", sshutil.ShellQuote(encoded))
	if _, err := io.WriteString(conn, cmd); err != nil {
		return err
	}

	if err := waitForAny(ctx, conn, []string{"__BSDCTL_PROVISION_DONE__"}, 120*time.Second); err != nil {
		return fmt.Errorf("serial provisioning failed: %w", err)
	}
	return nil
}

func waitForAny(ctx context.Context, conn net.Conn, markers []string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var acc bytes.Buffer
	buf := make([]byte, 1024)

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("expected one of %v", markers)
		}
		_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, err := conn.Read(buf)
		if n > 0 {
			acc.Write(buf[:n])
			text := acc.String()
			for _, m := range markers {
				if strings.Contains(text, m) {
					return nil
				}
			}
			// Cap memory while preserving tail for marker matching.
			if acc.Len() > 16384 {
				tail := text[len(text)-4096:]
				acc.Reset()
				acc.WriteString(tail)
			}
		}
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return err
		}
	}
}
