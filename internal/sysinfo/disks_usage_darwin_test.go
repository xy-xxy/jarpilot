//go:build darwin

package sysinfo

import "testing"

func TestParseDarwinAPFSUsageMapsSinglePhysicalStoreOnly(t *testing.T) {
	disks := []PhysicalDisk{{Name: "disk0", Size: 500}, {Name: "disk1", Size: 800}}
	data := []byte(`{"Containers":[
	  {"CapacityCeiling":100,"CapacityFree":30,"PhysicalStores":[{"DeviceIdentifier":"disk0s1"}]},
	  {"CapacityCeiling":200,"CapacityFree":50,"PhysicalStores":[{"DeviceIdentifier":"disk0s2"}]},
	  {"CapacityCeiling":300,"CapacityFree":20,"PhysicalStores":[{"DeviceIdentifier":"disk0s3"},{"DeviceIdentifier":"disk1s1"}]}
	]}`)
	parseDarwinAPFSUsage(data, disks)
	if disks[0].Used == nil || *disks[0].Used != 220 || disks[1].Used != nil {
		t.Fatalf("incorrect physical APFS usage: %+v", disks)
	}
}
