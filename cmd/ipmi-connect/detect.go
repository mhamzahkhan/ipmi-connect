package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/mhamzahkhan/ipmi-connect/internal/ami"
	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
	"github.com/mhamzahkhan/ipmi-connect/internal/trust"
)

const (
	probeDialTimeout = 1500 * time.Millisecond
	probeHTTPTimeout = 2 * time.Second
	// discoverTimeout is longer than probeHTTPTimeout: iDRAC8 web servers can take ~2s to answer.
	discoverTimeout = 5 * time.Second
	// discoverReplyLimit bounds how much of a /cgi-bin/discover reply is read; real ones are ~250 bytes.
	discoverReplyLimit = 4096
)

// selectTrustedVendor determines whether AMI can use HTTP before probing web TLS.
// Dell and Supermicro still require web trust before HTTP-based detection or login.
func selectTrustedVendor(ctx context.Context, opts options, policy *trust.Policy, ask func(string) bool, open func(string, int) bool) (bmc.TargetType, error) {
	target := bmc.TargetType(strings.ToLower(opts.Type))
	auto := target == bmc.TargetAuto
	if auto {
		log.Printf("[Probe] Detecting BMC vendor for %s...", opts.Host)
		// 7578 is shared with Dell; only 7582 identifies AMI here.
		if open(opts.Host, ami.PortTLS) {
			target = bmc.TargetAMI
		}
	}

	if target != bmc.TargetAMI || !opts.AllowInsecureChannels {
		if err := checkTrust(ctx, policy, opts.Host, ask); err != nil {
			return "", err
		}
	}
	if target == bmc.TargetAuto {
		target = detectVendor(opts.Host, tlsPolicyFor(policy, opts.Host), open)
	}
	if auto {
		log.Printf("[Probe] Target identified as: %s", strings.ToUpper(string(target)))
	}
	return target, nil
}

// detectVendor distinguishes Dell from Supermicro by KVM port or web banner.
func detectVendor(host string, tlsPolicy bmc.TLSPolicy, open func(string, int) bool) bmc.TargetType {
	if open(host, 7578) { // Avocent APCP on the C6220; also used by plaintext AMI
		return bmc.TargetDell
	}
	if open(host, 5900) {
		if isIDRAC(host, tlsPolicy) { // Avocent APCP on 5900
			return bmc.TargetDell
		}
		return bmc.TargetSupermicro // ATEN RFB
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
