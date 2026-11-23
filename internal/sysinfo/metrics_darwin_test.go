//go:build darwin

package sysinfo

import "testing"

func TestParseDarwinNetstatLinkRowsOnce(t *testing.T) {
	data := "Name Mtu Network Address Ipkts Ierrs Ibytes Opkts Oerrs Obytes Coll\n" +
		"lo0 16384 <Link#1> 4 0 100 4 0 100 0\n" +
		"en0 1500 <Link#5> aa:bb 10 2 1024 20 3 2048 0\n" +
		"en0 1500 192.0.2 192.0.2.5 10 - 1024 20 - 2048 -\n"
	got, ok := parseDarwinNetstat(data)
	if !ok || got.receiveBytes != 1024 || got.sendBytes != 2048 || got.receiveErrors != 2 || got.sendErrors != 3 {
		t.Fatalf("netstat: %+v %v", got, ok)
	}
}
