package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"syscall"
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
	probePageLimit     = 32 << 10
)

// Choose the web transport before asking for credentials. A login attempt is never replayed over HTTP.
func selectTrustedVendor(ctx context.Context, opts options, policy *trust.Policy, ask func(string) bool, open func(string, int) bool) (target bmc.TargetType, useHTTP bool, err error) {
	target = bmc.TargetType(strings.ToLower(opts.Type))
	auto := target == bmc.TargetAuto
	if auto {
		log.Printf("[Probe] Detecting BMC vendor for %s...", opts.Host)
	}

	if err := checkTrust(ctx, policy, opts.Host, ask); err != nil {
		allowHTTP := opts.AllowInsecureChannels && (auto || target == bmc.TargetAMI)
		if !allowHTTP || ctx.Err() != nil || !httpsUnavailable(err) {
			return "", false, err
		}
		if !probeAMI(ctx, bmc.HTTPBaseURL(opts.Host)) {
			return "", false, fmt.Errorf("%w; could not identify MegaRAC over HTTP", err)
		}
		log.Printf("[Probe] HTTPS unavailable; using HTTP for MegaRAC. Credentials and session tokens will be sent in plaintext.")
		return bmc.TargetAMI, true, nil
	}
	if auto {
		target = detectVendor(ctx, opts.Host, tlsPolicyFor(policy, opts.Host), open)
		if target == bmc.TargetAuto {
			if err := ctx.Err(); err != nil {
				return "", false, err
			}
			return "", false, errors.New("could not detect BMC vendor; specify --type dell|supermicro|ami")
		}
		log.Printf("[Probe] Target identified as: %s", strings.ToUpper(string(target)))
	}
	return target, false, nil
}

// ProbeWithFallback joins the modern and legacy handshake errors. Some
// MegaRAC HTTP ports silently ignore both TLS hellos. A TLS alert from
// either attempt must still prevent a downgrade.
func httpsUnavailable(err error) bool {
	var probes interface{ Unwrap() []error }
	if errors.As(err, &probes) {
		attempts := probes.Unwrap()
		return len(attempts) == 2 && noHTTPSReply(attempts[0]) && noHTTPSReply(attempts[1])
	}
	op, ok := errors.AsType[*net.OpError](err)
	return ok && op.Op == "dial" && (errors.Is(op, syscall.ECONNREFUSED) || op.Timeout())
}

func noHTTPSReply(err error) bool {
	if header, ok := errors.AsType[tls.RecordHeaderError](err); ok {
		return string(header.RecordHeader[:]) == "HTTP/"
	}
	if op, ok := errors.AsType[*net.OpError](err); ok {
		return op.Op == "read" && op.Timeout()
	}
	return errors.Is(err, context.DeadlineExceeded)
}

func detectVendor(ctx context.Context, host string, tlsPolicy bmc.TLSPolicy, open func(string, int) bool) bmc.TargetType {
	origin := bmc.BaseURL(host)
	config := tlsPolicy("https")
	client := probeClient(probeHTTPTimeout, config)
	defer client.CloseIdleConnections()
	body, server := probeGET(ctx, client, origin+"/", probePageLimit)
	switch {
	case isMegaRACPage(body):
		return bmc.TargetAMI
	case strings.Contains(server, "appweb"):
		return bmc.TargetDell
	}
	if hasAMISessionAPI(ctx, client, origin) {
		return bmc.TargetAMI
	}
	if isIDRAC(ctx, host, tlsPolicy) {
		return bmc.TargetDell
	}

	// Older firmware may not expose a recognizable web response.
	switch {
	case ctx.Err() != nil:
		return bmc.TargetAuto
	case open(host, ami.PortTLS):
		return bmc.TargetAMI
	case open(host, 7578):
		return bmc.TargetDell
	case open(host, 5900):
		return bmc.TargetSupermicro
	}
	return bmc.TargetAuto
}

func probeClient(timeout time.Duration, config *tls.Config) *http.Client {
	client := bmc.NewHTTPClient(timeout, config)
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// Some BMCs serve login pages compressed even when the client does not ask.
	client.Transport.(*http.Transport).DisableCompression = false
	return client
}

func probeGET(ctx context.Context, client *http.Client, url string, limit int64) (body, server string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", ""
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", ""
	}
	defer resp.Body.Close()
	// The Dell C6220 identifies itself as Appweb on a redirect from /.
	server = strings.ToLower(resp.Header.Get("Server"))
	if resp.StatusCode != http.StatusOK {
		return "", server
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return "", server
	}
	return string(raw), server
}

func isMegaRACPage(body string) bool {
	return strings.Contains(strings.ToLower(body), "<title>megarac sp</title>")
}

func hasAMISessionAPI(ctx context.Context, client *http.Client, origin string) bool {
	body, _ := probeGET(ctx, client, origin+"/rpc/WEBSES/validate.asp", discoverReplyLimit)
	return strings.Contains(body, "WEBVAR_JSONVAR_WEB_SESSION_VALIDATE") && strings.Contains(body, "HAPI_STATUS")
}

func probeAMI(ctx context.Context, origin string) bool {
	client := probeClient(probeHTTPTimeout, nil)
	defer client.CloseIdleConnections()
	body, _ := probeGET(ctx, client, origin+"/", probePageLimit)
	return isMegaRACPage(body) || hasAMISessionAPI(ctx, client, origin)
}

// isIDRAC reports whether the web server answers /cgi-bin/discover as an iDRAC (iDRAC7 or iDRAC8).
// That endpoint needs no login.
func isIDRAC(ctx context.Context, host string, tlsPolicy bmc.TLSPolicy) bool {
	client := probeClient(discoverTimeout, tlsPolicy("https"))
	defer client.CloseIdleConnections()
	body, _ := probeGET(ctx, client, bmc.BaseURL(host)+"/cgi-bin/discover", discoverReplyLimit)
	return strings.Contains(body, "<ENDPOINTTYPE>iDRAC7</ENDPOINTTYPE>") ||
		strings.Contains(body, "<ENDPOINTTYPE>iDRAC8</ENDPOINTTYPE>")
}

func portOpen(host string, port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(bmc.HostName(host), fmt.Sprint(port)), probeDialTimeout)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}
