//go:build darwin

package agent

import "golang.org/x/sys/unix"

// resourceSameVolume: macOS joins a read-only system volume and a data volume
// of one APFS container under "/", and only the first is listed as mounted.
func resourceSameVolume(mount, path uint64, mountPoint, target string) bool {
	if mount == path {
		return true
	}
	var st unix.Statfs_t
	if mountPoint != "/" || unix.Statfs(target, &st) != nil {
		return false
	}
	return unix.ByteSliceToString(st.Mntonname[:]) == "/System/Volumes/Data"
}
