//go:build linux

package sysinfo

import "testing"

func TestParseCoreCPUStats(t *testing.T) {
	got := parseCoreCPUStats("cpu 9 0 3 20 2 0 0 0\ncpu0 4 0 1 10 1 0 0 0\ncpu1 5 0 2 10 1 0 0 0\nintr 123\n")
	if len(got) != 2 || got[0].idle != 11 || got[0].total != 16 || got[1].idle != 11 || got[1].total != 18 {
		t.Fatalf("cores: %+v", got)
	}
}

func TestPhysicalBlockNameExcludesVirtualDevices(t *testing.T) {
	for _, name := range []string{"sda", "nvme0n1", "vda", "mmcblk0"} {
		if !physicalBlockName(name) {
			t.Fatalf("whole disk %s rejected", name)
		}
	}
	for _, name := range []string{"loop0", "ram0", "zram0", "dm-0", "md0"} {
		if physicalBlockName(name) {
			t.Fatalf("virtual disk %s accepted", name)
		}
	}
}
