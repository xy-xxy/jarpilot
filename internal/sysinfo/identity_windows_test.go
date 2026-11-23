//go:build windows

package sysinfo

import "testing"

func TestWindowsReleaseName(t *testing.T) {
	for _, tc := range []struct {
		major, minor, build uint32
		productType         byte
		want                string
	}{
		{10, 0, 22631, 1, "Windows 11"},
		{10, 0, 19045, 1, "Windows 10"},
		{10, 0, 20348, 3, "Windows Server 2022"},
		{6, 1, 7601, 1, "Windows 7"},
	} {
		if got := windowsReleaseName(tc.major, tc.minor, tc.build, tc.productType); got != tc.want {
			t.Errorf("Windows version %d.%d.%d: got %q, want %q", tc.major, tc.minor, tc.build, got, tc.want)
		}
	}
}
