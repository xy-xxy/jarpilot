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
