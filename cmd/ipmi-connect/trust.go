package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
	"github.com/mhamzahkhan/ipmi-connect/internal/trust"
)

const trustDialTimeout = 5 * time.Second

// openTrustStore opens the trust file under the user's config directory. Without one, the
// decisions last for this run only.
func openTrustStore() *trust.Store {
	dir, err := os.UserConfigDir()
	if err != nil {
		log.Printf("[Trust] No config directory (%v); trust decisions will not be saved", err)
		return trust.NewMemoryStore()
	}
	store, err := trust.OpenStore(filepath.Join(dir, "ipmi-connect", "trust.json"))
	if err != nil {
		log.Fatalf("[Trust] %v", err)
	}
	return store
}

// newTrustPolicy builds the policy for host from the trust store and the command line. It fails
// on a malformed --trust-fingerprint.
func newTrustPolicy(store *trust.Store, host string, opts options) (*trust.Policy, error) {
	p := &trust.Policy{Store: store, Device: trust.DeviceKey(bmc.HostName(host)), AllowLegacyTLS: opts.AllowLegacyTLS}
	for _, fp := range opts.TrustFingerprints {
		c, err := trust.ParseFingerprint(fp)
		if err != nil {
			return nil, fmt.Errorf("--trust-fingerprint %q: %w", fp, err)
		}
		p.Accept = append(p.Accept, c)
	}
	return p, nil
}

// tlsPolicyFor returns the bmc.TLSPolicy the vendor clients use for host.
func tlsPolicyFor(p *trust.Policy, host string) bmc.TLSPolicy {
	name := bmc.HostName(host)
	return func(endpoint string) *tls.Config { return p.ClientConfig(name, endpoint) }
}

// errNotTrusted means the user declined, or could not be asked, to trust the BMC.
var errNotTrusted = errors.New("the BMC is not trusted; run in a terminal to be asked, or pass " +
	"--trust-fingerprint <SHA-256> (and --allow-legacy-tls if it needs obsolete TLS)")

// checkTrust makes sure the BMC's web certificate and TLS settings are trusted before any
// credential is sent. The first time, it shows the certificate and asks; a yes pins the
// certificate and, if the BMC needs it, allows obsolete TLS for it from then on.
func checkTrust(ctx context.Context, p *trust.Policy, host string, ask func(question string) bool) error {
	addr, name := webAddress(host, "443"), bmc.HostName(host)
	dial := func(ctx context.Context) (net.Conn, error) {
		d := net.Dialer{Timeout: trustDialTimeout}
		return d.DialContext(ctx, "tcp", addr)
	}
	res, err := trust.ProbeWithFallback(ctx, dial, name, "https")
	if err != nil {
		return fmt.Errorf("TLS handshake with %s: %w", addr, err)
	}
	needLegacy := res.Legacy && !p.Legacy()
	certErr := p.CheckCertificate(name, res)
	var unknown *trust.UnknownCertificateError
	switch {
	case certErr == nil && !needLegacy:
		return nil
	case certErr != nil && !errors.As(certErr, &unknown):
		// A changed certificate: someone in the path, or a regenerated certificate.
		return fmt.Errorf("%w\nIf the BMC's certificate was regenerated, check the new fingerprint on its "+
			"console and run again with --trust-fingerprint %s", certErr, res.Cert.Fingerprint)
	}

	if !ask(describeTrustQuestion(p.Device, res, certErr != nil, needLegacy)) {
		return errNotTrusted
	}
	if certErr != nil {
		if err := p.Store.Trust(p.Device, res.Cert.Fingerprint, false); err != nil {
			return err
		}
	}
	if needLegacy {
		if err := p.Store.AllowLegacyTLS(p.Device); err != nil {
			return err
		}
	}
	if path := p.Store.Path(); path != "" {
		log.Printf("[Trust] Saved the decision for %s in %s", p.Device, path)
	}
	return nil
}

// describeTrustQuestion explains what the user is asked to accept.
func describeTrustQuestion(device string, res trust.ProbeResult, unknownCert, needLegacy bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n%s presents this certificate:\n", device)
	fmt.Fprintf(&b, "  Subject:     %s\n  Issuer:      %s\n", res.Cert.Subject, res.Cert.Issuer)
	fmt.Fprintf(&b, "  Valid:       %s to %s\n", res.Cert.NotBefore.Format(time.DateOnly), res.Cert.NotAfter.Format(time.DateOnly))
	fmt.Fprintf(&b, "  Key:         %s\n  SHA-256:     %s\n", res.Cert.Key, res.Cert.Fingerprint)
	if unknownCert {
		b.WriteString("\nNo certificate authority vouches for it")
		if res.Cert.SelfSigned {
			b.WriteString(" (it is self-signed)")
		}
		b.WriteString(". Compare the fingerprint with the one the BMC shows locally before trusting it.\n")
	}
	if needLegacy {
		fmt.Fprintf(&b, "\nIt only supports obsolete TLS (%s, %s), which an attacker in the network path\n"+
			"may be able to weaken. Trusting it allows that for this BMC.\n", res.Version, res.Cipher)
	}
	b.WriteString("\nTrust this BMC from now on?")
	return b.String()
}

// askOnTerminal returns a function that asks a yes/no question on stderr and reads the answer
// from stdin. Without a terminal it answers no, so unattended runs never trust anything
// implicitly; once ctx ends (Ctrl+C) it answers no without waiting for the line.
func askOnTerminal(ctx context.Context) func(question string) bool {
	return func(question string) bool {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			_, _ = fmt.Fprintln(os.Stderr, question+" (no terminal to answer on)")
			return false
		}
		answer := make(chan bool, 1)
		go func() { answer <- askYesNo(os.Stdin, os.Stderr, question) }()
		select {
		case yes := <-answer:
			return yes
		case <-ctx.Done():
			return false
		}
	}
}

// askYesNo writes question and reads one line; only "y" or "yes" is a yes.
func askYesNo(in io.Reader, out io.Writer, question string) bool {
	_, _ = fmt.Fprint(out, question+" [y/N] ")
	line, _ := bufio.NewReader(in).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}
