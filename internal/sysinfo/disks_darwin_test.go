//go:build darwin

package sysinfo

import "testing"

func TestParseDarwinPhysicalDisksExcludesPartitions(t *testing.T) {
	data := []byte(`{"AllDisksAndPartitions":[{"DeviceIdentifier":"disk0","Size":500000000000,"Partitions":[{"DeviceIdentifier":"disk0s1","Size":100000000000}]},{"DeviceIdentifier":"disk1","Size":1000000000000}]}`)
	disks := parseDarwinPhysicalDisks(data)
	if len(disks) != 2 || disks[0].Name != "disk0" || disks[1].Name != "disk1" || disks[1].Size != 1000000000000 {
		t.Fatalf("whole disks: %+v", disks)
	}
}
