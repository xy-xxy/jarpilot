//go:build linux

package sysinfo

import "testing"

func TestParseOSRelease(t *testing.T) {
	for _, tc := range []struct{ data, name, version string }{
		{`NAME="Ubuntu"` + "\n" + `VERSION_ID="22.04"`, "Ubuntu", "22.04"},
		{`NAME="CentOS Linux"` + "\n" + `VERSION_ID="7"`, "CentOS Linux", "7"},
		{`NAME="Kylin Linux Advanced Server"` + "\n" + `VERSION_ID="V10"`, "银河麒麟", "V10"},
	} {
		name, version := parseOSRelease(tc.data)
		if name != tc.name || version != tc.version {
			t.Errorf("parseOSRelease(%q) = %q, %q", tc.data, name, version)
		}
	}
}
