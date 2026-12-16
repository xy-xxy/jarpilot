//go:build linux

package agent

import (
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func newDiskTool() (*diskTool, string) {
	if os.Geteuid() != 0 {
		return nil, "Agent 不是以 root 运行，无法挂载磁盘"
	}
	for _, name := range []string{"lsblk", "wipefs", "blkid", "mount", "umount", "findmnt"} {
		if _, err := exec.LookPath(name); err != nil {
			return nil, "机器上缺少 " + name + " 命令，无法挂载磁盘"
		}
	}
	d := &diskTool{run: runDiskCommand, lookPath: exec.LookPath, exclusive: openDeviceExclusively, usage: mountUsage, fstab: "/etc/fstab", mountinfo: "/proc/self/mountinfo", root: "/"}
	// A service can live in its own mount namespace; mounts have to be made in,
	// and checked against, the one of the whole system.
	own, err1 := os.Readlink("/proc/self/ns/mnt")
	host, err2 := os.Readlink("/proc/1/ns/mnt")
	if err1 == nil && err2 == nil && own != host {
		if _, err := exec.LookPath("nsenter"); err != nil {
			return nil, "Agent 运行在独立的挂载空间且机器上没有 nsenter，无法挂载磁盘"
		}
		d.mountinfo = "/proc/1/mountinfo"
		d.run = func(timeout time.Duration, name string, args ...string) (string, error) {
			return runDiskCommand(timeout, "nsenter", append([]string{"--target", "1", "--mount", "--", name}, args...)...)
		}
	}
	return d, ""
}

// openDeviceExclusively succeeds only if nothing in the kernel holds the block
// device.
func openDeviceExclusively(device string) error {
	fd, err := unix.Open(device, unix.O_RDONLY|unix.O_EXCL|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFBLK {
		return syscall.ENOTBLK
	}
	return nil
}

func mountUsage(path string) (used, available uint64, ok bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil || st.Blocks < st.Bfree {
		return 0, 0, false
	}
	size := uint64(st.Bsize)
	return (st.Blocks - st.Bfree) * size, st.Bavail * size, true
}
