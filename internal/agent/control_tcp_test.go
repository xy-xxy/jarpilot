package agent

import "testing"

func TestIPAllowed(t *testing.T) {
	cases := []struct {
		name   string
		allow  []string
		remote string
		want   bool
	}{
		{"空白名单放行", nil, "10.0.0.9:5555", true},
		{"精确匹配", []string{"192.168.1.10"}, "192.168.1.10:6000", true},
		{"精确不匹配则拒", []string{"192.168.1.10"}, "192.168.1.11:6000", false},
		{"CIDR 命中", []string{"192.168.1.0/24"}, "192.168.1.200:7", true},
		{"CIDR 未命中", []string{"192.168.1.0/24"}, "192.168.2.5:7", false},
		{"多条任一命中", []string{"10.0.0.1", "192.168.1.0/24"}, "192.168.1.5:7", true},
		{"无端口的裸 IP", []string{"192.168.1.10"}, "192.168.1.10", true},
		{"空串项被忽略", []string{"", "192.168.1.10"}, "192.168.1.10:1", true},
		{"全不匹配", []string{"10.0.0.0/8"}, "192.168.1.10:1", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ipAllowed(tc.allow, tc.remote); got != tc.want {
				t.Errorf("ipAllowed(%v, %q) = %v, want %v", tc.allow, tc.remote, got, tc.want)
			}
		})
	}
}
