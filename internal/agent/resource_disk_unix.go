//go:build linux || darwin

package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"jarpilot/internal/sysinfo"
)

func resourceMountPath(path string) string { return path }

func samePath(a, b string) bool { return filepath.Clean(a) == filepath.Clean(b) }

func hideBallastDir(string) {} // the leading dot is enough

// resourceVolumeID tells filesystems apart.
func resourceVolumeID(path string) (uint64, bool) {
	var st syscall.Stat_t
	if syscall.Stat(path, &st) != nil {
		return 0, false
	}
	return uint64(st.Dev), true
}

// fileAllocation is the space the file takes, holes excluded.
func fileAllocation(info os.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Blocks >= 0 {
		return uint64(st.Blocks) * 512
	}
	return uint64(info.Size())
}

// resourceDiskMount returns the mount point of the local disk partition that
// holds path. Memory-backed and network filesystems are not among mounts: a
// ballast on the first would eat memory, on the second other machines' space.
func resourceDiskMount(path string, mounts []sysinfo.MountUsage) (string, error) {
	device, ok := resourceVolumeID(path)
	if !ok {
		return "", fmt.Errorf("无法访问 %s", path)
	}
	best := ""
	for _, m := range mounts {
		if id, ok := resourceVolumeID(m.Path); !ok || !resourceSameVolume(id, device, m.Path, path) {
			continue
		}
		if within := m.Path == "/" || path == m.Path || strings.HasPrefix(path, m.Path+"/"); best == "" || within && len(m.Path) > len(best) {
			best = m.Path
		}
	}
	if best == "" {
		return "", fmt.Errorf("%s 不在本机可写的磁盘分区上，不能用于占位", path)
	}
	return best, nil
}
