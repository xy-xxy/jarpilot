package agent

import "testing"

func TestControlTLSConfigRequiresCertificatePair(t *testing.T) {
	for _, cfg := range []*AgentConfig{
		{ControlTLSCertFile: "cert.pem"},
		{ControlTLSKeyFile: "key.pem"},
	} {
		c := &Connector{cfg: cfg}
		if _, err := c.controlTLSConfig(); err == nil {
			t.Fatal("incomplete certificate configuration should fail")
		}
	}
	c := &Connector{cfg: &AgentConfig{}}
	if got, err := c.controlTLSConfig(); err != nil || got != nil {
		t.Fatalf("TLS disabled = %#v, %v; want nil, nil", got, err)
	}
}

func TestExternallyBoundControlListenerDetection(t *testing.T) {
	for _, tc := range []struct {
		addr string
		want bool
	}{
		{"127.0.0.1:7720", false},
		{"[::1]:7720", false},
		{"0.0.0.0:7720", true},
		{":7720", true},
		{"192.168.1.10:7720", true},
	} {
		if got := externallyBound(tc.addr); got != tc.want {
			t.Errorf("externallyBound(%q)=%v, want %v", tc.addr, got, tc.want)
		}
	}
}
