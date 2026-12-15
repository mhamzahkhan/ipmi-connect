package bmc

import (
	"crypto/tls"
	"net"
	"net/http"
	"net/http/cookiejar"
	"time"
)

// TLSPolicy returns the client TLS configuration for one of a BMC's endpoints: "https" for its
// web server, "kvm" for its KVM port. The CLI builds one from the trust store
// (internal/trust), which verifies or pins the certificate.
type TLSPolicy func(endpoint string) *tls.Config

// UnverifiedTLS is a TLSPolicy that accepts any certificate, with TLS 1.0 and permissive
// ciphers, for tests against in-process fakes. Never use it against a real BMC.
func UnverifiedTLS(string) *tls.Config {
	return &tls.Config{
		InsecureSkipVerify: true, //nolint:gosec // test fakes only
		MinVersion:         tls.VersionTLS10,
		MaxVersion:         tls.VersionTLS12,
		CipherSuites: []uint16{
			tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_RSA_WITH_AES_256_CBC_SHA,
			tls.TLS_RSA_WITH_AES_128_CBC_SHA,
			tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,
			tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
			tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA,
			tls.TLS_ECDHE_RSA_WITH_3DES_EDE_CBC_SHA,
		},
	}
}

// NewHTTPClient returns an *http.Client for a BMC's web server with tlsConfig, timeouts and a
// cookie jar.
func NewHTTPClient(timeout time.Duration, tlsConfig *tls.Config) *http.Client {
	transport := &http.Transport{
		TLSClientConfig: tlsConfig,
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:       10,
		IdleConnTimeout:    30 * time.Second,
		DisableCompression: true,
	}

	jar, _ := cookiejar.New(nil)

	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		Jar:       jar,
	}
}
