package fileshare

import (
	"context"
	"fmt"
	"strings"

	"github.com/ronancalloway/bsdctl/internal/instance"
	"github.com/ronancalloway/bsdctl/internal/sshutil"
)

// DefaultSLIRPHostIP is QEMU user-mode networking's gateway IP pointing to the Linux host.
const DefaultSLIRPHostIP = "10.0.2.2"

// MountNFS mounts a host NFSv3 export inside FreeBSD using base mount_nfs (no FUSE needed).
func MountNFS(ctx context.Context, inst *instance.InstanceConfig, paths instance.Paths, hostIP, hostPath, guestPath string, readOnly bool) error {
	if hostIP == "" {
		hostIP = DefaultSLIRPHostIP
	}
	nfsOpts := "nfsv3,tcp"
	if readOnly {
		nfsOpts += ",ro"
	}
	priv := "doas "
	if inst.User == "root" {
		priv = ""
	}
	cmd := fmt.Sprintf(
		"%smkdir -p %s && %smount_nfs -o %s %s:%s %s",
		priv,
		sshutil.ShellQuote(guestPath),
		priv,
		nfsOpts,
		sshutil.ShellQuote(hostIP),
		sshutil.ShellQuote(hostPath),
		sshutil.ShellQuote(guestPath),
	)
	out, err := sshutil.Output(ctx, inst, paths, cmd)
	if err != nil {
		return fmt.Errorf("mount_nfs failed: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}
