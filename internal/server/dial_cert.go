package server

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"time"
)

const maxDialCertificateSize = 256 << 10

// validateEndpointCertificate pins the exact Agent leaf certificate. Keeping
// only the certificate block also prevents a mistakenly uploaded private key
// from being persisted with the dial addresses.
func validateEndpointCertificate(endpoint string, uploaded []byte) (string, *x509.Certificate, error) {
	if len(uploaded) == 0 || len(uploaded) > maxDialCertificateSize {
		return "", nil, fmt.Errorf("CRT 证书为空或超过 256 KiB")
	}
	plain, _ := splitLegacyEndpoint(endpoint)
	plain, _ = splitTLSEndpoint(plain)
	address := plain
	if relay, ok := parseRelayEndpoint(plain); ok {
		address = relay.target
	}
	if _, webAddress, ok := controlWebTarget(address, false); ok {
		address = webAddress
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return "", nil, fmt.Errorf("拨号目标地址无效")
	}
	der := uploaded
	if block, _ := pem.Decode(uploaded); block != nil {
		if block.Type != "CERTIFICATE" {
			return "", nil, fmt.Errorf("请上传 Agent 的 CRT 证书，不要上传私钥")
		}
		der = block.Bytes
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return "", nil, fmt.Errorf("CRT 证书无法解析: %w", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	if _, err := cert.Verify(x509.VerifyOptions{Roots: pool, DNSName: host, CurrentTime: time.Now(), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		return "", nil, fmt.Errorf("CRT 证书与拨号目标不匹配或已失效: %w", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})), cert, nil
}
