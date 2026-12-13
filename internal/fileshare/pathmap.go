// Package fileshare implements host<->FreeBSD path mapping, reverse-SFTP/SSHFS mounts, NFS helpers, and tar sync.
package fileshare

import (
	"path/filepath"
	"strings"

	"github.com/ronancalloway/bsdctl/internal/config"
)

// MapHostToGuest translates a host CWD to a guest path using longest matching HostPath prefix.
func MapHostToGuest(hostCWD string, mounts []config.MountSpec) (string, bool) {
	if hostCWD == "" || len(mounts) == 0 {
		return "", false
	}
	cleanCWD := filepath.Clean(hostCWD)

	bestLen := -1
	bestGuest := ""

	for _, m := range mounts {
		if m.HostPath == "" || m.GuestPath == "" {
			continue
		}
		cleanHost := filepath.Clean(m.HostPath)
		rel, err := filepath.Rel(cleanHost, cleanCWD)
		if err != nil {
			continue
		}
		if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if len(cleanHost) > bestLen {
			bestLen = len(cleanHost)
			if rel == "." {
				bestGuest = filepath.Clean(m.GuestPath)
			} else {
				bestGuest = filepath.ToSlash(filepath.Join(m.GuestPath, rel))
			}
		}
	}

	if bestLen < 0 {
		return "", false
	}
	return bestGuest, true
}
