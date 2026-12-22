package bmc

import (
	"net"
	"net/url"
	"strings"
)

// BaseURL returns the https:// origin for a BMC host (name, IPv4, IPv6, optionally with a
// port), bracketing IPv6 literals so a path can be appended.
func BaseURL(host string) string {
	return baseURL(host, "https")
}

// HTTPBaseURL returns the plaintext HTTP origin, preserving an explicit port.
func HTTPBaseURL(host string) string {
	return baseURL(host, "http")
}

func baseURL(host, scheme string) string {
	h := host
	if name, port, err := net.SplitHostPort(host); err == nil {
		h = net.JoinHostPort(name, port)
	} else if bare := strings.Trim(host, "[]"); strings.Contains(bare, ":") {
		h = "[" + bare + "]"
	}
	return (&url.URL{Scheme: scheme, Host: h}).String()
}

// HostName returns host without the web port, for dialing the BMC's other ports (KVM, virtual
// media, vendor probes). IPv6 literals come back unbracketed, as net.JoinHostPort expects.
func HostName(host string) string {
	if name, _, err := net.SplitHostPort(host); err == nil {
		return name
	}
	return strings.Trim(host, "[]")
}
