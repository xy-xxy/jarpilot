package agent

import "testing"

func TestMachineWebTargetOnlyAgentLocalIP(t *testing.T) {
	for _, address := range []string{"127.0.0.1:8080", "[::1]:8080"} {
		if err := validateMachineWebTarget(address); err != nil {
			t.Fatalf("local %s: %v", address, err)
		}
	}
	for _, address := range []string{"8.8.8.8:80", "0.0.0.0:80", "127.0.0.1:0", "example.com:80", "127.0.0.1:99999"} {
		if err := validateMachineWebTarget(address); err == nil {
			t.Fatalf("nonlocal target accepted: %s", address)
		}
	}
}
