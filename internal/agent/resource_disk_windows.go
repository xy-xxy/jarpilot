//go:build windows

package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"jarpilot/internal/sysinfo"
)

// resourceMountPath turns the "D:" sysinfo reports, which Windows takes for
// the current directory of that drive, into its root.
func resourceMountPath(path string) string {
	if len(path) == 2 && path[1] == ':' {
		return path + `\`
	}
	return path
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func hideBallastDir(dir string) {
	if p, err := windows.UTF16PtrFromString(dir); err == nil {
		_ = windows.SetFileAttributes(p, windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED)
	}
}

// resourceVolumeID is the serial number a volume gets when it is formatted.
func resourceVolumeID(path string) (uint64, bool) {
	root, err := windows.UTF16PtrFromString(filepath.VolumeName(path) + `\`)
	if err != nil {
		return 0, false
	}
	var serial uint32
	if windows.GetVolumeInformation(root, nil, 0, &serial, nil, nil, nil, 0) != nil {
		return 0, false
	}
	return uint64(serial), true
}

func fileAllocation(info os.FileInfo) uint64 { return uint64(info.Size()) }

// resourceDiskMount returns the root of the local fixed drive that holds path;
// network shares and removable drives are not among mounts.
func resourceDiskMount(path string, mounts []sysinfo.MountUsage) (string, error) {
	volume := filepath.VolumeName(path)
	for _, m := range mounts {
		if len(volume) == 2 && strings.EqualFold(filepath.VolumeName(m.Path), volume) {
			return resourceMountPath(strings.ToUpper(volume)), nil
		}
	}
	return "", fmt.Errorf("%s 不在本机固定磁盘上，不能用于占位", path)
}
