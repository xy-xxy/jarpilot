//go:build linux

package sysinfo

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxPhysicalDiskUsageMountMapping(t *testing.T) {
	mounts := parseLinuxMountInfo([]byte("31 24 8:1 / /mnt/data\\040files rw,relatime - ext4 /dev/sda1 rw\n32 24 8:1 /sub /mnt/bind rw - ext4 /dev/sda1 rw\n"))
	if len(mounts) != 2 || mounts[0].device != "8:1" || mounts[0].path != "/mnt/data files" {
		t.Fatalf("mountinfo parse: %+v", mounts)
	}
	if got := linuxPhysicalBlock("/sys/devices/pci/block/nvme0n1/nvme0n1p1"); got != "nvme0n1" {
		t.Fatalf("NVMe partition parent = %q", got)
	}
	if got := linuxPhysicalBlock("/sys/devices/virtual/block/dm-0"); got != "" {
		t.Fatalf("virtual device treated as physical: %q", got)
	}
	root := t.TempDir()
	target := filepath.Join(root, "devices", "pci", "block", "sda", "sda1")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "dev", "block"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "dev", "block", "8:1")); err != nil {
		t.Fatal(err)
	}
	if got := linuxMountPhysicalDisk(root, "8:1", make(map[string]bool)); got != "sda" {
		t.Fatalf("mounted partition mapped to %q", got)
	}
}
