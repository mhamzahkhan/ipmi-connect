package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/mhamzahkhan/ipmi-connect/internal/ami"
	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
)

const (
	probeDialTimeout = 1500 * time.Millisecond
	probeHTTPTimeout = 2 * time.Second
	// discoverTimeout is longer than probeHTTPTimeout: iDRAC8 web servers can take ~2s to answer.
	discoverTimeout = 5 * time.Second
	// discoverReplyLimit bounds how much of a /cgi-bin/discover reply is read; real ones are ~250 bytes.
	discoverReplyLimit = 4096
)

// detectVendor guesses the BMC vendor from its open KVM port, then its web server banner,
// defaulting to Dell. Port 5900 is ATEN's, unless the web server says it is an iDRAC7/8.
func detectVendor(host string, tlsPolicy bmc.TLSPolicy) bmc.TargetType {
	if found := detectByPort(host, tlsPolicy, portOpen); found != bmc.TargetAuto {
		return found
	}

	client := bmc.NewHTTPClient(probeHTTPTimeout, tlsPolicy("https"))
	req, err := http.NewRequest("GET", bmc.BaseURL(host)+"/", nil)
	if err != nil {
		return bmc.TargetDell
	}
	if resp, err := client.Do(req); err == nil {
		defer resp.Body.Close()
		switch serverHeader := strings.ToLower(resp.Header.Get("Server")); {
		case strings.Contains(serverHeader, "appweb"):
			return bmc.TargetDell
		case strings.Contains(serverHeader, "lighttpd"):
			return bmc.TargetSupermicro
		}
	}
	return bmc.TargetDell
}

func detectByPort(host string, tlsPolicy bmc.TLSPolicy, open func(string, int) bool) bmc.TargetType {
	if open(host, ami.PortTLS) {
		return bmc.TargetAMI
	}
	if open(host, 7578) { // Avocent APCP on the C6220; also used by plaintext AMI
		return bmc.TargetDell
	}
	if open(host, 5900) {
		if isIDRAC(host, tlsPolicy) { // Avocent APCP on 5900
			return bmc.TargetDell
		}
		return bmc.TargetSupermicro // ATEN RFB
	}

	return bmc.TargetAuto
}

// isIDRAC reports whether the web server answers /cgi-bin/discover as an iDRAC (iDRAC7 or iDRAC8).
// That endpoint needs no login.
func isIDRAC(host string, tlsPolicy bmc.TLSPolicy) bool {
	resp, err := bmc.NewHTTPClient(discoverTimeout, tlsPolicy("https")).Get(bmc.BaseURL(host) + "/cgi-bin/discover")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, discoverReplyLimit))
	return err == nil && strings.Contains(string(body), "<ENDPOINTTYPE>iDRAC")
}

func portOpen(host string, port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(bmc.HostName(host), fmt.Sprint(port)), probeDialTimeout)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}
