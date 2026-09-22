package agent

import (
	"crypto/tls"
	"fmt"
)

func (c *Connector) controlTLSConfig() (*tls.Config, error) {
	cert, key := c.cfg.ControlTLSCertFile, c.cfg.ControlTLSKeyFile
	if cert == "" && key == "" {
		return nil, nil
	}
	if cert == "" || key == "" {
		return nil, fmt.Errorf("必须同时配置 control_tls_cert_file 和 control_tls_key_file")
	}
	pair, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		return nil, err
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}}, nil
}
