//go:build linux

package sysinfo

import "testing"

func TestParseLinuxMachineCounters(t *testing.T) {
	disk, ok := parseLinuxDiskstats("8 0 sda 12 0 100 30 20 0 200 50 0 0 0\n", 8, 0)
	if !ok || disk.device != "sda" || disk.readBytes != 51200 || disk.writeBytes != 102400 || disk.reads != 12 || disk.writeTimeMS != 50 {
		t.Fatalf("disk: %+v %v", disk, ok)
	}
	if _, ok := parseLinuxDiskstats("8 0 sda 12 0 100 30 20 0 200 50", 8, 1); ok {
		t.Fatal("accepted wrong device")
	}
	net, ok := parseLinuxNetdev("lo: 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16\neth0: 100 2 3 4 5 6 7 8 200 9 10 11 12 13 14 15\n")
	if !ok || net.receiveBytes != 100 || net.sendBytes != 200 || net.receiveErrors != 3 || net.sendDrops != 11 {
		t.Fatalf("net: %+v %v", net, ok)
	}
	some, full, ok := parseLinuxPressure("some avg10=3.25 avg60=1.00 total=10\nfull avg10=0.50 avg60=0.00 total=2\n")
	if !ok || some != 3.25 || full != .5 {
		t.Fatalf("pressure: %v %v %v", some, full, ok)
	}
}
