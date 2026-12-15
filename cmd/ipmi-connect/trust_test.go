package main

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mhamzahkhan/ipmi-connect/internal/trust"
)

// tlsBMC is a fake BMC web server with a self-signed certificate; legacyOnly limits it to
// TLS 1.0 with a CBC suite, like the C6220 and X8DTL.
func tlsBMC(t *testing.T, legacyOnly bool) (host, fingerprint string) {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	if legacyOnly {
		srv.TLS = &tls.Config{
			MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS10, //nolint:gosec // simulates an old BMC
			CipherSuites: []uint16{tls.TLS_RSA_WITH_AES_128_CBC_SHA},
		}
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String(), trust.Fingerprint(srv.Certificate())
}

func TestCheckTrust(t *testing.T) {
	tests := []struct {
		name        string
		legacyOnly  bool
		answer      bool
		wantErr     error
		wantPinned  bool
		wantLegacy  bool
		wantAsked   bool
		wantInAsked string
	}{
		{"user trusts a new self-signed BMC", false, true, nil, true, false, true, "self-signed"},
		{"user declines", false, false, errNotTrusted, false, false, true, ""},
		{"legacy-only BMC asks once for both", true, true, nil, true, true, true, "obsolete TLS (TLS 1.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host, fp := tlsBMC(t, tt.legacyOnly)
			store := trust.NewMemoryStore()
			p, err := newTrustPolicy(store, host, options{})
			if err != nil {
				t.Fatal(err)
			}
			var asked string
			err = checkTrust(context.Background(), p, host, func(q string) bool { asked = q; return tt.answer })
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("checkTrust = %v, want %v", err, tt.wantErr)
			}
			if (asked != "") != tt.wantAsked || !strings.Contains(asked, tt.wantInAsked) || !strings.Contains(asked, fp) {
				t.Errorf("question = %q", asked)
			}
			d, _ := store.Get(p.Device)
			if pinned := len(d.Fingerprints) == 1 && d.Fingerprints[0] == fp; pinned != tt.wantPinned {
				t.Errorf("pins = %v, want pinned=%v", d.Fingerprints, tt.wantPinned)
			}
			if d.LegacyTLS != tt.wantLegacy {
				t.Errorf("legacy consent = %v, want %v", d.LegacyTLS, tt.wantLegacy)
			}
			if err == nil {
				// Trusted now: a second run asks nothing.
				if err := checkTrust(context.Background(), p, host, func(string) bool { t.Error("asked again"); return false }); err != nil {
					t.Errorf("second checkTrust = %v", err)
				}
			}
		})
	}
}

func TestCheckTrustWithFingerprintFlagNeedsNoQuestion(t *testing.T) {
	host, fp := tlsBMC(t, true)
	store := trust.NewMemoryStore()
	p, err := newTrustPolicy(store, host, options{TrustFingerprints: []string{strings.ToLower(fp)}, AllowLegacyTLS: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := checkTrust(context.Background(), p, host, func(string) bool { t.Error("asked"); return false }); err != nil {
		t.Fatalf("checkTrust = %v", err)
	}
	if d, _ := store.Get(p.Device); len(d.Fingerprints) != 1 || d.LegacyTLS {
		t.Errorf("device = %+v, want the pin saved and legacy consent left to the flag", d)
	}
}

func TestCheckTrustRefusesAChangedCertificate(t *testing.T) {
	host, fp := tlsBMC(t, false)
	store := trust.NewMemoryStore()
	p, _ := newTrustPolicy(store, host, options{})
	if err := store.Trust(p.Device, strings.Repeat("ab", 32), false); err != nil {
		t.Fatal(err)
	}
	err := checkTrust(context.Background(), p, host, func(string) bool { t.Error("asked"); return true })
	var changed *trust.CertificateChangedError
	if !errors.As(err, &changed) || !strings.Contains(err.Error(), "--trust-fingerprint "+fp) {
		t.Fatalf("checkTrust = %v, want a changed-certificate error naming the new fingerprint", err)
	}
}

func TestNewTrustPolicyRejectsABadFingerprint(t *testing.T) {
	if _, err := newTrustPolicy(trust.NewMemoryStore(), "192.0.2.1", options{TrustFingerprints: []string{"abc"}}); err == nil {
		t.Error("accepted a malformed fingerprint")
	}
}

func TestAskYesNo(t *testing.T) {
	for in, want := range map[string]bool{"y\n": true, "YES\n": true, "n\n": false, "\n": false, "": false, "yep\n": false} {
		var out strings.Builder
		if got := askYesNo(strings.NewReader(in), &out, "Trust?"); got != want {
			t.Errorf("askYesNo(%q) = %v, want %v", in, got, want)
		}
	}
}
